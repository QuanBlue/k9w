import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import { createComponent, createElement, createNode, findAll, insert, render, textOf, type Node } from "../test/renderer";
import { ApiError } from "../api";
import { DISCOVERY } from "../test/fixtures";
import { Registry } from "../resources";
import { prefillAssistant, prefillText } from "./prefill";
import { emptyConv, type ConvState } from "./state";
import type { Store } from "./store";
import type { AiInfo, Card, ConversationSummary, ModelInfo, ViewContext } from "./wire";

const listenersMap = new WeakMap<Node, Map<string, Set<(e: any) => void>>>();

vi.mock("../test/renderer", async (importOriginal) => {
  const mod = await importOriginal<typeof import("../test/renderer")>();
  const origCreateElement = mod.createElement;
  return {
    ...mod,
    createElement: (tag: string) => {
      const n = origCreateElement(tag);
      patchNode(n, listenersMap);
      return n;
    },
  };
});

vi.mock("solid-js/web", () => ({
  Dynamic: (props: any) => {
    const el = createElement(props.component);
    el.props.class = props.class;
    insert(el, () => props.children);
    return el;
  },
}));

// The full-screen side list is sized by a splitter that measures the real DOM: not here.
vi.mock("../components/Splitter", () => ({ Splitter: () => null }));

vi.mock("./guard", async (importOriginal) => {
  const mod = await importOriginal<typeof import("./guard")>();
  return {
    ...mod,
    shownTracker: (clock?: () => number) => mod.shownTracker(clock ?? (() => Date.now())),
  };
});

const apiHook = vi.hoisted(() => ({
  list: null as null | (() => Promise<any>),
  del: null as null | ((id: string) => Promise<any>),
  rename: null as null | ((id: string, title: string) => Promise<any>),
}));
const menuHook = vi.hoisted(() => ({
  last: null as null | { title: string; items: { label: string; key?: string; danger?: boolean; run: () => void }[] },
}));
vi.mock("../components/ContextMenu", async (importOriginal) => {
  const mod = await importOriginal<typeof import("../components/ContextMenu")>();
  return {
    ...mod,
    menuAt: (e: MouseEvent, title: string, items: any[]) => {
      menuHook.last = { title, items };
      mod.menuAt(e, title, items);
    },
  };
});
vi.mock("./api", async (importOriginal) => {
  const mod = await importOriginal<typeof import("./api")>();
  return {
    ...mod,
    listConversations: () => (apiHook.list ? apiHook.list() : mod.listConversations()),
    deleteConversation: (id: string) => (apiHook.del ? apiHook.del(id) : mod.deleteConversation(id)),
    renameConversation: (id: string, title: string) => (apiHook.rename ? apiHook.rename(id, title) : mod.renameConversation(id, title)),
  };
});

import { Conversation, type Mode } from "./Conversation";

const MODELS: ModelInfo[] = [
  { ref: "openai/gpt-4", label: "GPT-4", provider: "OpenAI", redact: true, key: "shared" },
  { ref: "anthropic/claude", label: "Claude", provider: "Anthropic", redact: false, key: "own" },
  { ref: "local/off", label: "NoKey", provider: "Local", redact: true, unavailable: true },
];

const INFO: AiInfo = { models: MODELS, readOnly: false, toolCallsPerTurn: 10, userKeys: true };

const CARD: Card = {
  id: "prop-1",
  kind: "apply",
  gvr: "v1/configmaps",
  namespace: "default",
  name: "app-cfg",
  before: "a: 1\n",
  after: "a: 2\n",
  reason: "update config",
  risk: "low",
  undo: "revert",
  executable: true,
  typeName: false,
  expires: new Date(Date.now() + 600_000).toISOString(),
};

const walk = (n: Node): Node[] => [n, ...n.kids.flatMap(walk)];
/** d (or the row's ✕) asks first: this answers the dialog with its Delete button (the form's submit). */
const confirmDelete = (root: Node) => {
  const form = walk(root).find((n) => n.tag === "form" && textOf(n).includes("This cannot be undone"))!;
  form.props.onSubmit({ preventDefault() {} });
};
const contains = (a: Node, b: unknown): boolean => a === b || a.kids.some((k) => contains(k, b));
const hasClass = (n: Node, cls: string): boolean => {
  const raw = String(n.props.class ?? "").split(/\s+/);
  if (raw.includes(cls)) return true;
  return !!n.props.classList?.[cls];
};

function patchNode(n: Node, listenersMap: WeakMap<Node, Map<string, Set<(e: any) => void>>>) {
  const a = n as any;
  if (a.__patched) return;
  a.__patched = true;
  a.isConnected = true;
  a.style = a.style ?? { height: "" };
  a.scrollTop = a.scrollTop ?? 0;
  a.scrollHeight = a.scrollHeight ?? 200;
  a.clientHeight = a.clientHeight ?? 100;
  a.value = a.value ?? "";
  a.selectionStart = a.selectionStart ?? 0;
  a.selectionEnd = a.selectionEnd ?? 0;
  a.focus = vi.fn();
  a.select = vi.fn();
  a.blur = vi.fn();
  a.scrollIntoView = vi.fn();
  a.setSelectionRange = vi.fn((s: number, e: number) => {
    a.selectionStart = s;
    a.selectionEnd = e;
  });
  a.contains = (other: unknown) => contains(n, other);
  a.classList = { contains: (c: string) => hasClass(n, c) };
  a.closest = (sel: string) => {
    const parts = sel.split(",").map((s) => s.trim());
    let cur: Node | undefined = n;
    while (cur) {
      for (const p of parts) {
        if (p.startsWith(".") && hasClass(cur, p.slice(1))) return cur;
        if (p.startsWith("[role=") && cur.props.role === p.slice(6, -1)) return cur;
        if (p === cur.tag) return cur;
      }
      cur = cur.parent;
    }
    return null;
  };
  a.querySelector = (sel: string) => {
    const classes = [...sel.matchAll(/\.([a-zA-Z0-9_-]+)/g)].map((m) => m[1]!);
    if (classes.length === 0) return null;
    // match last class (and all classes on the same node or ancestor)
    const targetCls = classes.at(-1)!;
    return walk(n).find((x) => {
      if (!hasClass(x, targetCls)) return false;
      return classes.every((c) => {
        let cur: Node | undefined = x;
        while (cur) {
          if (hasClass(cur, c)) return true;
          cur = cur.parent;
        }
        return false;
      });
    }) ?? null;
  };
  a.addEventListener = (t: string, fn: (e: any) => void) => {
    let m = listenersMap.get(n);
    if (!m) listenersMap.set(n, (m = new Map()));
    if (!m.has(t)) m.set(t, new Set());
    m.get(t)!.add(fn);
  };
  a.removeEventListener = (t: string, fn: (e: any) => void) => {
    listenersMap.get(n)?.get(t)?.delete(fn);
  };
}

function makeStore(initial?: Partial<ConvState>, initInfo?: AiInfo | null) {
  const [state, setState] = createSignal<ConvState>({ ...emptyConv("openai/gpt-4"), ...initial });
  const [info, setInfo] = createSignal<AiInfo | null | undefined>(initInfo);
  const [loadError, setLoadError] = createSignal("");
  const [executing, setExecuting] = createSignal(false);
  const [details, setDetails] = createSignal<Record<string, string>>({});
  const [conflicts, setConflicts] = createSignal<Record<string, string>>({});

  const store: Store = {
    state,
    info,
    loadError,
    model: () => info()?.models.find((m) => m.ref === state().model),
    executing,
    details,
    conflicts,
    load: vi.fn(async () => {}),
    refresh: vi.fn(async () => {}),
    setModel: vi.fn((ref: string) => setState((s) => ({ ...s, model: ref }))),
    askFinding: vi.fn(() => true),
    ask: vi.fn(),
    answer: vi.fn(),
    confirm: vi.fn(async () => {}),
    reject: vi.fn(),
    stop: vi.fn(),
    compact: vi.fn(),
    newConversation: vi.fn(() => setState((s) => ({ ...emptyConv(s.model) }))),
    open: vi.fn(async (id: string) => {
      setState((s) => ({ ...s, conv: id }));
    }),
    scope: vi.fn((sc) => setState((s) => ({ ...s, ...(sc.ns !== undefined ? { ns: sc.ns } : {}), ...(sc.goal !== undefined ? { goal: sc.goal } : {}) }))),
    dispose: vi.fn(),
  };

  return { store, setState, setInfo, setLoadError, setExecuting, setDetails, setConflicts };
}

interface Env {
  docKeys: Set<(e: any) => void>;
  docListeners: Map<string, Set<(e: any) => void>>;
  modalActive: boolean;
  selection: any;
  reduced: boolean;
  clipboardWrite: ReturnType<typeof vi.fn>;
  execCommand: ReturnType<typeof vi.fn>;
  createdAnchors: any[];
  createdUrls: string[];
  revokedUrls: string[];
}

function setupGlobals(): Env {
  const env: Env = {
    docKeys: new Set(),
    docListeners: new Map(),
    modalActive: false,
    selection: null,
    reduced: false,
    clipboardWrite: vi.fn(async () => {}),
    execCommand: vi.fn(() => true),
    createdAnchors: [],
    createdUrls: [],
    revokedUrls: [],
  };
  vi.stubGlobal("document", {
    addEventListener: (t: string, fn: (e: any) => void) => {
      if (t === "keydown") env.docKeys.add(fn);
      if (!env.docListeners.has(t)) env.docListeners.set(t, new Set());
      env.docListeners.get(t)!.add(fn);
    },
    removeEventListener: (t: string, fn: (e: any) => void) => {
      if (t === "keydown") env.docKeys.delete(fn);
      env.docListeners.get(t)?.delete(fn);
    },
    querySelector: (sel: string) => (env.modalActive && sel.includes("data-modal") ? {} : null),
    createElement: (tag: string) => {
      const el: any = {
        tag,
        value: "",
        href: "",
        download: "",
        style: {},
        select: vi.fn(),
        click: vi.fn(),
        remove: vi.fn(),
      };
      if (tag === "a") env.createdAnchors.push(el);
      return el;
    },
    body: { appendChild: vi.fn() },
    execCommand: (...args: any[]) => (env.execCommand as any)(...args),
  });
  vi.stubGlobal("window", {
    innerWidth: 1000,
    innerHeight: 800,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    getSelection: () => env.selection,
  });
  vi.stubGlobal("getSelection", () => env.selection);
  vi.stubGlobal("matchMedia", () => ({ matches: env.reduced }));
  vi.stubGlobal("navigator", { clipboard: { writeText: (...args: any[]) => (env.clipboardWrite as any)(...args) } });
  vi.stubGlobal("URL", {
    createObjectURL: vi.fn(() => {
      const u = `blob:test-${env.createdUrls.length}`;
      env.createdUrls.push(u);
      return u;
    }),
    revokeObjectURL: vi.fn((u: string) => env.revokedUrls.push(u)),
  });
  return env;
}

function mountConv(opts: {
  mode?: Mode;
  state?: Partial<ConvState>;
  info?: AiInfo | null | undefined;
  context?: ViewContext | null;
  reg?: Registry | null;
  onKeys?: (() => void) | undefined;
  onAdminAI?: (() => void) | undefined;
  namespaces?: string[];
  ns?: string;
  listObjects?: (gvr: string, ns: string, on: (f: any) => void) => () => void;
  noNamespaces?: boolean;
  noNs?: boolean;
} = {}) {
  const env = setupGlobals();
  const reg = opts.reg === undefined ? new Registry(DISCOVERY) : opts.reg;
  const [ctx, setCtx] = createSignal<ViewContext | null>(opts.context === undefined ? { gvr: "v1/pods", namespace: "shop", name: "web-1", view: "describe" } : opts.context);
  const [mode, setMode] = createSignal<Mode>(opts.mode ?? "panel");
  const st = makeStore(opts.state, "info" in opts ? opts.info : INFO);
  const listeners = listenersMap;
  const callbacks = {
    open: vi.fn(),
    onClose: vi.fn(),
    onToggleSize: vi.fn(),
    onFocusView: vi.fn(),
    onFocusChange: vi.fn(),
    onKeys: "onKeys" in opts ? opts.onKeys : vi.fn(),
    onAdminAI: opts.onAdminAI,
  };

  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(Conversation as any, {
        store: st.store,
        get mode() {
          return mode();
        },
        context: ctx,
        reg: () => reg,
        open: callbacks.open,
        onClose: callbacks.onClose,
        onToggleSize: callbacks.onToggleSize,
        onFocusView: callbacks.onFocusView,
        onFocusChange: callbacks.onFocusChange,
        onKeys: callbacks.onKeys,
        onAdminAI: callbacks.onAdminAI,
        namespaces: opts.noNamespaces ? undefined : () => opts.namespaces ?? ["default", "shop", "kube-system"],
        ns: opts.noNs ? undefined : () => opts.ns ?? "shop",
        listObjects: opts.listObjects,
      }) as any,
    root,
  );

  const patch = () => walk(root).forEach((n) => patchNode(n, listeners));
  patch();

  const aiRoot = () => walk(root).find((n) => hasClass(n, "ai-root"))!;
  const textarea = () => findAll(root, "textarea")[0];
  const logEl = () => walk(root).find((n) => hasClass(n, "ai-log"));

  const focusInside = () => {
    patch();
    listeners.get(aiRoot())?.get("focusin")?.forEach((fn) => fn({}));
  };
  const focusOut = (relatedTarget: unknown = null) => {
    patch();
    listeners.get(aiRoot())?.get("focusout")?.forEach((fn) => fn({ relatedTarget }));
  };

  const key = (k: string, extra: Record<string, any> = {}) => {
    patch();
    const e = {
      key: k,
      code: extra.code ?? "",
      ctrlKey: false,
      metaKey: false,
      altKey: false,
      shiftKey: false,
      repeat: false,
      defaultPrevented: false,
      isComposing: false,
      target: extra.target ?? aiRoot(),
      preventDefault: vi.fn(() => (e.defaultPrevented = true)),
      stopPropagation: vi.fn(),
      ...extra,
    };
    env.docKeys.forEach((fn) => fn(e));
    patch();
    return e;
  };

  const type = (value: string, caret = value.length) => {
    patch();
    const ta = textarea()! as any;
    ta.value = value;
    ta.selectionStart = caret;
    ta.selectionEnd = caret;
    ta.props.onInput({ currentTarget: ta });
    patch();
  };

  return { root, env, st, callbacks, setCtx, setMode, patch, aiRoot, textarea, logEl, focusInside, focusOut, key, type, dispose };
}

describe("Conversation", () => {
  beforeEach(() => {
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ conversations: [] }), { status: 200 }));
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("renders loading, unavailable, loadError with retry, no-provider, status badges, goal, and prefill", async () => {
    const m = mountConv({ info: undefined });
    expect(textOf(m.root)).toContain("Loading…");
    expect(m.st.store.load).toHaveBeenCalled();

    // Esc while not ready closes
    m.focusInside();
    m.key("Escape");
    expect(m.callbacks.onClose).toHaveBeenCalledTimes(1);

    // info === null -> unavailable banner
    m.st.setInfo(null);
    expect(textOf(m.root)).toContain("not available for this account");

    // loadError -> retry button
    m.st.setInfo(undefined);
    m.st.setLoadError("network down");
    expect(textOf(m.root)).toContain("network down");
    findAll(m.root, "button").find((b) => textOf(b).includes("retry"))!.props.onClick();
    expect(m.st.store.load).toHaveBeenCalledTimes(2);

    // no providers configured
    m.st.setLoadError("");
    m.st.setInfo({ models: [], readOnly: false, toolCallsPerTurn: 0, userKeys: false });
    expect(textOf(m.root)).toContain("No AI provider");

    // ready with readOnly, redact off, ns, goal, and prefill
    prefillAssistant("Why is web-1 crashing?");
    m.st.setInfo({ ...INFO, readOnly: true });
    m.st.setState((s) => ({ ...s, model: "anthropic/claude", ns: "shop", goal: "fix crashes" }));
    await Promise.resolve();
    m.patch();
    expect(textOf(m.root)).toContain("Claude");
    expect(textOf(m.root)).toContain("secret filter: off");
    expect(textOf(m.root)).toContain("read-only");
    expect(textOf(m.root)).toContain("ns: shop");
    expect(textOf(m.root)).toContain("goal: fix crashes");
    expect((m.textarea() as any).props.value).toBe("Why is web-1 crashing?");

    // clicking goal clears it
    const goalBtn = findAll(m.root, "button").find((b) => hasClass(b, "ai-goal"))!;
    goalBtn.props.onMouseDown({ preventDefault: vi.fn() });
    goalBtn.props.onClick();
    expect(m.st.store.scope).toHaveBeenCalledWith({ goal: "" });

    // model() undefined fallback
    m.st.setState((s) => ({ ...s, model: "missing/ref" }));
    expect(textOf(m.root)).toContain("no model is configured on this server");

    m.dispose();
  });

  it("handles welcome starters, alt-1..6, recent conversations, context chip, citations, and clickToInput", async () => {
    const recents: ConversationSummary[] = [
      { id: "c1", title: "Pod crash", updated: new Date(Date.now() - 60_000).toISOString(), model: "openai/gpt-4" },
      { id: "c2", title: "", updated: new Date(Date.now() - 120_000).toISOString(), model: "openai/gpt-4" },
    ];
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ conversations: recents }), { status: 200 }));

    const m = mountConv();
    m.focusInside();
    await vi.waitFor(() => expect(textOf(m.root)).toContain("Pod crash"));
    expect(textOf(m.root)).toContain("(untitled)");

    // starter click fills input
    const sugBtn = findAll(m.root, "button").find((b) => hasClass(b, "ai-sug-card"))!;
    sugBtn.props.onMouseDown({ preventDefault: vi.fn() });
    sugBtn.props.onClick();
    expect((m.textarea() as any).props.value).toContain("web-1");

    // alt-1 fills input
    m.type("");
    m.key("1", { altKey: true, code: "Digit1" });
    expect((m.textarea() as any).props.value).toContain("web-1");

    // open recent conversation (success and error)
    const recBtn = findAll(m.root, "button").find((b) => hasClass(b, "ai-rec"))!;
    recBtn.props.onClick();
    await Promise.resolve();
    expect(m.st.store.open).toHaveBeenCalledWith("c1");

    (m.st.store.open as any).mockRejectedValueOnce(new Error("boom"));
    recBtn.props.onClick();
    await vi.waitFor(() => expect(textOf(m.root)).toContain("cannot open that conversation: boom"));

    // context chip click drops it
    const chipBtn = findAll(m.root, "button").find((b) => hasClass(b, "ai-chip"))!;
    chipBtn.props.onMouseDown({ preventDefault: vi.fn() });
    chipBtn.props.onClick();
    expect(findAll(m.root, "button").some((b) => hasClass(b, "ai-chip"))).toBe(false);

    // cite via q key (pickCite) up to 4 times (4th shows hint) and drop chip
    const logNode = m.logEl()!;
    const removeAllRanges = vi.fn();
    for (let i = 1; i <= 4; i++) {
      m.env.selection = {
        rangeCount: 1,
        isCollapsed: false,
        anchorNode: logNode,
        focusNode: logNode,
        toString: () => `quote line ${i}`,
        removeAllRanges,
        getRangeAt: () => ({ getClientRects: () => [{ right: 10, bottom: 10 }], getBoundingClientRect: () => ({ right: 10, bottom: 10 }) }),
      };
      m.key("q");
    }
    expect(textOf(m.root)).toContain("three quotes at most");
    const citeChip = findAll(m.root, "button").find((b) => hasClass(b, "ai-cite-chip"))!;
    citeChip.props.onClick();
    expect(findAll(m.root, "button").filter((b) => hasClass(b, "ai-cite-chip"))).toHaveLength(2);

    // clickToInput focuses input on plain div, ignores button & non-collapsed selection
    m.env.selection = null;
    m.aiRoot().props.onClick({ target: m.aiRoot() });
    await Promise.resolve();
    expect((m.textarea() as any).focus).toHaveBeenCalled();

    m.aiRoot().props.onClick({ target: null });
    m.aiRoot().props.onClick({ target: sugBtn });

    // focusout outside calls onFocusChange(false)
    m.focusOut(null);
    expect(m.callbacks.onFocusChange).toHaveBeenCalledWith(false);
    m.dispose();
  });

  it("handles sending questions, answers, proposals, conflict force, and timers", async () => {
    vi.useFakeTimers();
    const m = mountConv();
    m.focusInside();
    const ta = m.textarea()!;

    // empty Enter does nothing
    m.key("Enter", { target: ta });
    expect(m.st.store.ask).not.toHaveBeenCalled();

    // escaped //cmd sends literal /cmd
    m.type("//help");
    m.key("Enter", { target: ta });
    expect(m.st.store.ask).toHaveBeenCalledWith("/help", expect.any(Object), []);

    // while running -> hint
    m.st.setState((s) => ({ ...s, running: true }));
    m.type("hello");
    m.key("Enter", { target: ta });
    expect(textOf(m.root)).toContain("an answer is on its way");
    m.st.setState((s) => ({ ...s, running: false }));

    // unavailable model -> hint
    m.st.setState((s) => ({ ...s, model: "local/off" }));
    m.type("hello");
    m.key("Enter", { target: ta });
    expect(textOf(m.root)).toContain("no API key");

    // no model -> hint
    m.st.setState((s) => ({ ...s, model: "" }));
    m.key("Enter", { target: ta });
    expect(textOf(m.root)).toContain("no model is configured");
    m.st.setState((s) => ({ ...s, model: "openai/gpt-4" }));

    // too many mentions -> hint
    m.type("@pod/a @pod/b @pod/c @pod/d @pod/e @pod/f @pod/g");
    m.key("Enter", { target: ta });
    expect(textOf(m.root)).toContain("mentions at most");

    // pending question: option click, digit key, free text answer
    m.st.setState((s) => ({
      ...s,
      waiting: "question",
      items: [{ kind: "question", question: { id: "q1", text: "Which one?", options: ["Alpha", "Beta"] } }],
    }));
    const optBtn = findAll(m.root, "button").find((b) => hasClass(b, "ai-opt"))!;
    optBtn.props.onMouseDown({ preventDefault: vi.fn() });
    optBtn.props.onClick();
    expect(m.st.store.answer).toHaveBeenCalledWith("", 0);

    m.type("");
    m.key("2", { target: ta });
    expect(m.st.store.answer).toHaveBeenCalledWith("", 1);

    m.type("custom");
    m.key("Enter", { target: ta });
    expect(m.st.store.answer).toHaveBeenCalledWith("custom");

    // pending proposal: tooSoon guard -> arm timer -> confirm -> conflict -> force -> reject
    const card2: Card = { ...CARD, id: "prop-guard", typeName: true };
    m.st.setState((s) => ({
      ...s,
      waiting: "proposal",
      items: [{ kind: "proposal", proposal: card2 }],
    }));
    m.patch();
    // immediate y -> tooSoon hint
    m.key("y");
    expect(textOf(m.root)).toContain("just appeared");

    // advance past guard delay
    vi.advanceTimersByTime(1500);
    // y with missing typed name -> hint
    m.key("y");
    expect(textOf(m.root)).toContain("app-cfg");

    // type name in .ai-name input and press Enter & Escape
    const nameInput = findAll(m.root, "input").find((i) => hasClass(i, "ai-name"))!;
    nameInput.props.onInput({ currentTarget: { value: "app-cfg" } });
    m.key("Escape", { target: nameInput });
    m.key("Enter", { target: nameInput });
    expect(m.st.store.confirm).toHaveBeenCalledWith();

    // f when no conflict -> hint
    m.key("f");
    expect(textOf(m.root)).toContain("nothing to force");

    // set conflict: y tells user to press f, f calls confirm(true)
    m.st.setConflicts({ "prop-guard": "conflict with kubectl" });
    m.key("y");
    expect(textOf(m.root)).toContain("press f to force apply");
    m.key("f");
    expect(m.st.store.confirm).toHaveBeenCalledWith(true);

    // empty Enter on proposal -> hint; text Enter -> reject(reason); n -> reject()
    m.type("");
    m.key("Enter", { target: ta });
    expect(textOf(m.root)).toContain("press y to confirm or n to reject");
    m.type("not safe");
    m.key("Enter", { target: ta });
    expect(m.st.store.reject).toHaveBeenCalledWith("not safe");
    m.key("n");
    expect(m.st.store.reject).toHaveBeenCalledWith();

    // clicking proposal open link calls callbacks.open
    const openBtn = findAll(m.root, "button").find((b) => hasClass(b, "ai-card-target"))!;
    openBtn.props.onClick();
    expect(m.callbacks.open).toHaveBeenCalled();

    m.dispose();
  });

  it("renders all transcript item types, tool line details/links/timers, live status, scrolling, and footer", () => {
    vi.useFakeTimers();
    const now = Date.now();
    const m = mountConv({
      state: {
        running: true,
        turn: { t0: now - 3000, last: now - 1000, chars: 120 },
        ctx: { used: 80_000, max: 100_000 },
        usage: { in: 5000, out: 1200 },
        items: [
          { kind: "user", text: "check pod" },
          { kind: "answer", text: "yes" },
          { kind: "tool", at: now - 2000, tool: { call: "t1", name: "describe", target: "describe pod shop/web-1", state: "start" } },
          { kind: "tool", at: now - 2000, end: now - 1500, tool: { call: "t2", name: "yaml", target: "yaml pod shop/web-1", state: "ok", note: "ok", ms: 450 } },
          { kind: "tool", tool: { call: "t3", name: "logs", target: "logs web-1", state: "error", note: "denied" } },
          { kind: "text", at: now - 1000, end: now, text: "All good.\n\nWant me to restart?" },
          { kind: "summary", text: "Done in 3s", tone: "ok", at: now - 3000, end: now },
          { kind: "note", text: "Stopped." },
          { kind: "notice", text: "Blocked." },
          { kind: "sys", text: "Compacted." },
        ],
      },
    });
    m.focusInside();
    vi.advanceTimersByTime(1200);

    // the steps of the finished turn are one folded line
    expect(textOf(m.root)).not.toContain("describe pod");
    const head = walk(m.root).find((n) => hasClass(n, "ai-steps-head"))!;
    expect(textOf(head)).toContain("3 steps · 1 failed");
    head.props.onMouseDown({ preventDefault: vi.fn() });
    head.props.onClick();
    expect(head.props["aria-expanded"]).toBe(true);

    const out = textOf(m.root);
    expect(out).toContain("check pod");
    expect(out).toContain("describe pod");
    expect(out).toContain("All good.");
    expect(out).toContain("Done in 3s");
    expect(out).toContain("Stopped.");
    expect(out).toContain("Blocked.");
    expect(out).toContain("Compacted.");
    expect(out).toContain("context 80%");
    expect(out).toContain("used 5k in / 1.2k out");

    // click tool link button -> opens object
    const toolLinkBtn = findAll(m.root, "button").find((b) => hasClass(b, "ai-link"))!;
    toolLinkBtn.props.onClick();
    expect(m.callbacks.open).toHaveBeenCalled();

    // click & keydown on tool row toggles details
    const toolRow = walk(m.root).find((n) => hasClass(n, "ai-tool-row"))!;
    toolRow.props.onMouseDown({ preventDefault: vi.fn() });
    toolRow.props.onClick({ target: toolRow });
    expect(walk(m.root).some((n) => hasClass(n, "ai-tool-detail"))).toBe(true);
    toolRow.props["on:keydown"]({ target: toolRow, currentTarget: toolRow, key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() });
    toolRow.props["on:keydown"]({ target: toolRow, currentTarget: toolRow, key: "x", preventDefault: vi.fn(), stopPropagation: vi.fn() });

    // t key toggles all toolsOpen
    m.key("t");
    expect(walk(m.root).some((n) => hasClass(n, "ai-tool-detail"))).toBe(true);

    // scroll keys and onScroll
    const log = m.logEl()! as any;
    log.props.onScroll();
    for (const k of ["j", "k", "g", "G", "PageDown", "PageUp"]) m.key(k);

    m.dispose();
  });

  it("executes all slash commands and drives the slash popup", async () => {
    vi.useFakeTimers();
    const now = Date.now();
    const convs: ConversationSummary[] = [
      { id: "c1", title: "First", updated: new Date(now - 1000).toISOString(), model: "openai/gpt-4" },
      { id: "c2", title: "Second", updated: new Date(now - 2000).toISOString(), model: "openai/gpt-4" },
    ];
    let listFail = false;
    let delFail = false;
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      if (init?.method === "DELETE") {
        if (delFail) return new Response(JSON.stringify({ error: { code: "err", message: "del err" } }), { status: 500 });
        return new Response("{}", { status: 200 });
      }
      if (url.includes("/api/ai/conversations")) {
        if (listFail) return new Response(JSON.stringify({ error: { code: "err", message: "list err" } }), { status: 500 });
        return new Response(JSON.stringify({ conversations: convs }), { status: 200 });
      }
      return new Response("{}", { status: 200 });
    });

    const m = mountConv({ state: { conv: "c1", items: [{ kind: "text", text: "Answer text" }] } });
    m.focusInside();
    const ta = m.textarea()!;

    // slash popup navigation: ArrowDown, ArrowUp, Ctrl-n, Ctrl-p, Tab, Escape, mouse move & click
    m.type("/");
    expect(walk(m.root).some((n) => hasClass(n, "ai-slash"))).toBe(true);
    m.key("ArrowDown", { target: ta });
    m.key("ArrowUp", { target: ta });
    m.key("n", { target: ta, ctrlKey: true });
    m.key("p", { target: ta, ctrlKey: true });
    const slashRow = walk(m.root).find((n) => hasClass(n, "ai-slash-row"))!;
    slashRow.props.onMouseDown({ preventDefault: vi.fn() });
    slashRow.props.onMouseMove();
    m.key("Tab", { target: ta });
    m.type("/");
    m.key("Escape", { target: ta });
    expect(walk(m.root).some((n) => hasClass(n, "ai-slash"))).toBe(false);

    const run = async (cmd: string) => {
      m.type(cmd);
      m.key("Escape", { target: ta });
      m.key("Enter", { target: ta });
      await Promise.resolve();
      await Promise.resolve();
    };

    await run("/unknowncmd");
    expect(textOf(m.root)).toContain("unknown command /unknowncmd");

    await run("/help");
    expect(walk(m.root).some((n) => hasClass(n, "ai-help"))).toBe(true);

    await run("/model");
    expect(walk(m.root).some((n) => hasClass(n, "ai-models"))).toBe(true);
    m.key("Escape");

    await run("/model claude");
    expect(m.st.store.setModel).toHaveBeenCalledWith("anthropic/claude");
    await run("/model nope");
    expect(textOf(m.root)).toContain("no model matches");
    await run("/model nokey");
    expect(textOf(m.root)).toContain("no API key");

    await run("/stop");
    expect(textOf(m.root)).toContain("nothing is running");
    m.st.setState((s) => ({ ...s, running: true }));
    await run("/stop");
    expect(m.st.store.stop).toHaveBeenCalled();
    m.st.setState((s) => ({ ...s, running: false }));

    await run("/full");
    expect(m.callbacks.onToggleSize).toHaveBeenCalledTimes(1);
    await run("/panel"); // already panel -> no toggle
    expect(m.callbacks.onToggleSize).toHaveBeenCalledTimes(1);

    await run("/keys");
    expect(m.callbacks.onKeys).toHaveBeenCalledTimes(1);
    m.st.setInfo({ ...INFO, userKeys: false });
    await run("/keys");
    expect(textOf(m.root)).toContain("personal API keys are not offered");
    m.st.setInfo(INFO);

    await run("/context");
    expect(textOf(m.root)).toContain("context: shop/pods/web-1");
    await run("/context off");
    expect(textOf(m.root)).toContain("context dropped");
    await run("/context");
    expect(textOf(m.root)).toContain("context is off");
    await run("/context on");
    expect(textOf(m.root)).toContain("context: shop/pods/web-1");
    await run("/context bogus");
    expect(textOf(m.root)).toContain("usage: /context [on|off]");
    m.setCtx(null);
    await run("/context on");
    expect(textOf(m.root)).toContain("no context: nothing is selected");

    await run("/ns");
    expect(textOf(m.root)).toContain("not scoped to a namespace");
    await run("/ns prod");
    expect(m.st.store.scope).toHaveBeenCalledWith({ ns: "prod" });
    await run("/ns");
    expect(textOf(m.root)).toContain("scoped to the namespace prod");
    await run("/ns all");
    expect(m.st.store.scope).toHaveBeenCalledWith({ ns: "" });
    await run("/ns BAD_NS!");
    expect(textOf(m.root)).toContain("is not a namespace name");

    await run("/goal");
    expect(textOf(m.root)).toContain("no goal");
    await run("/goal stabilize pods");
    expect(m.st.store.scope).toHaveBeenCalledWith({ goal: "stabilize pods" });
    await run("/goal");
    expect(textOf(m.root)).toContain("goal: stabilize pods");
    await run("/goal clear");
    expect(m.st.store.scope).toHaveBeenCalledWith({ goal: "" });

    // /copy: clipboard ok, clipboard fail -> execCommand true & false, no answer
    await run("/copy");
    expect(m.env.clipboardWrite).toHaveBeenCalledWith("Answer text");
    m.env.clipboardWrite.mockRejectedValueOnce(new Error("denied"));
    m.env.execCommand.mockReturnValueOnce(true);
    await run("/copy");
    expect(textOf(m.root)).toContain("copied");
    m.env.clipboardWrite.mockRejectedValueOnce(new Error("denied"));
    m.env.execCommand.mockReturnValueOnce(false);
    await run("/copy");
    expect(textOf(m.root)).toContain("could not copy");
    m.st.setState((s) => ({ ...s, items: [] }));
    await run("/copy");
    expect(textOf(m.root)).toContain("no answer to copy");

    // /compact: running/waiting, idle, no conv
    m.st.setState((s) => ({ ...s, running: true }));
    await run("/compact");
    expect(textOf(m.root)).toContain("wait for the answer");
    m.st.setState((s) => ({ ...s, running: false }));
    await run("/compact");
    expect(m.st.store.compact).toHaveBeenCalled();

    // /export
    await run("/export");
    expect(m.env.createdAnchors).toHaveLength(1);
    expect(m.env.createdAnchors[0].click).toHaveBeenCalled();
    vi.advanceTimersByTime(1100);
    expect(m.env.revokedUrls).toHaveLength(1);

    // /history: error then success, navigation, delete error, delete current conv, open
    listFail = true;
    await run("/history");
    await vi.advanceTimersByTimeAsync(0);
    expect(textOf(m.root)).toContain("list err");
    const histBackdrop = walk(m.root).find((n) => hasClass(n, "menu-backdrop"))!;
    histBackdrop.props.onMouseDown({ target: histBackdrop, currentTarget: histBackdrop, preventDefault() {} });

    listFail = false;
    await run("/history");
    await vi.advanceTimersByTimeAsync(0);
    m.patch();
    m.key("j");
    m.key("k");
    delFail = true;
    m.key("d");
    confirmDelete(m.root);
    await vi.advanceTimersByTimeAsync(0);
    expect(textOf(m.root)).toContain("del err");

    delFail = false;
    m.key("d"); // deletes c1 (current conv -> calls newConversation)
    confirmDelete(m.root);
    await vi.advanceTimersByTimeAsync(0);
    expect(m.st.store.newConversation).toHaveBeenCalled();
    m.key("Enter"); // opens c2
    await vi.advanceTimersByTimeAsync(0);
    expect(m.st.store.open).toHaveBeenCalledWith("c2");

    await run("/new");
    await run("/compact"); // no conv -> err
    expect(textOf(m.root)).toContain("nothing to compact");

    await run("/quit");
    expect(m.callbacks.onClose).toHaveBeenCalled();
    m.dispose();
  });

  it("drives @ mentions popup, listObjects subscription, model picker, and shortcuts", () => {
    let tableCb: ((f: any) => void) | undefined;
    const unsub = vi.fn();
    const listObjects = vi.fn((_gvr: string, _ns: string, cb: (f: any) => void) => {
      tableCb = cb;
      return unsub;
    });

    const m = mountConv({ listObjects });
    m.focusInside();
    const ta = m.textarea()!;

    // typing @ opens kind list; Enter accepts first kind
    m.type("@po");
    expect(walk(m.root).some((n) => hasClass(n, "ai-mention-list"))).toBe(true);
    m.key("Enter", { target: ta });
    expect((ta as any).props.value).toContain("@pod/");
    expect(listObjects).toHaveBeenCalled();

    // feed rows, diff, and err to listObjects callback
    tableCb!({ t: "rows", rows: [{ uid: "u1", ns: "shop", name: "web-1" }], more: true });
    tableCb!({ t: "rows", rows: [{ uid: "u2", ns: "shop", name: "web-2" }], more: false });
    tableCb!({ t: "diff", add: [{ uid: "u3", ns: "shop", name: "api-1" }], upd: [], del: ["u2"] });
    tableCb!({ t: "err", code: 403, message: "forbidden" });
    tableCb!({ t: "err", code: 500, message: "boom" });

    // click a mention row to accept
    const mentionRow = walk(m.root).find((n) => hasClass(n, "ai-slash-row"))!;
    mentionRow.props.onClick();
    expect((ta as any).props.value).toMatch(/@pod\//);

    // textarea scroll/keyup/click sync
    (ta as any).scrollTop = 12;
    ta.props.onScroll({ currentTarget: ta });
    ta.props.onKeyUp({ currentTarget: ta });
    ta.props.onClick({ currentTarget: ta });

    // model picker via m key: j/k, digit, unusable model hint, a (keys), Esc
    m.key("m");
    expect(walk(m.root).some((n) => hasClass(n, "ai-models"))).toBe(true);
    m.key("j");
    m.key("k");
    m.key("3"); // unusable -> stays open with hint
    expect(textOf(m.root)).toContain("no API key");
    m.key("2"); // Claude -> picks and closes
    expect(m.st.store.setModel).toHaveBeenCalledWith("anthropic/claude");

    // open via status button, close via backdrop click, then reopen and press 'a' for keys
    findAll(m.root, "button").find((b) => hasClass(b, "ai-model"))!.props.onClick();
    const modelBackdrop = walk(m.root).find((n) => hasClass(n, "menu-backdrop"))!;
    modelBackdrop.props.onMouseDown({ target: modelBackdrop, currentTarget: modelBackdrop, preventDefault() {} });
    findAll(m.root, "button").find((b) => hasClass(b, "ai-model"))!.props.onClick();
    m.key("a");
    expect(m.callbacks.onKeys).toHaveBeenCalled();

    // Shift-Tab cycles usable model; Tab calls onFocusView(1)
    m.key("Tab", { shiftKey: true });
    expect(m.st.store.setModel).toHaveBeenCalledWith("openai/gpt-4");
    m.key("Tab");
    expect(m.callbacks.onFocusView).toHaveBeenCalledWith(1);

    // ctrl-l (new), ctrl-e (size), Esc (leave input), i (focus input), ctrl-c (clear)
    m.type("draft text");
    m.key("c", { target: ta, ctrlKey: true });
    expect((ta as any).props.value).toBe("");
    m.key("Escape", { target: ta });
    m.key("i");
    m.key("l", { ctrlKey: true });
    expect(m.st.store.newConversation).toHaveBeenCalled();
    m.key("e", { ctrlKey: true });
    expect(m.callbacks.onToggleSize).toHaveBeenCalled();

    // modal open blocks keys
    m.env.modalActive = true;
    m.key("m");
    expect(walk(m.root).some((n) => hasClass(n, "ai-models"))).toBe(false);

    m.dispose();
  });

  it("drives full-screen conversation sidebar and filter keyboard navigation", async () => {
    const now = Date.now();
    const convs: ConversationSummary[] = [
      { id: "c1", title: "Alpha issue", updated: new Date(now - 1000).toISOString(), model: "openai/gpt-4" },
      { id: "c2", title: "Beta deploy", updated: new Date(now - 2000).toISOString(), model: "openai/gpt-4" },
    ];
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ conversations: convs }), { status: 200 }));

    const m = mountConv({ mode: "full", state: { conv: "c1" } });
    await vi.waitFor(() => expect(textOf(m.root)).toContain("Alpha issue"));
    m.patch();

    const side = walk(m.root).find((n) => hasClass(n, "ai-side"))!;
    // Tab from input focuses sidebar in full mode
    m.key("Tab");
    side.props["on:focusin"]();

    // sidebar keys: j, k, g, G, / (filter), filter typing, arrows, Enter, Esc
    m.key("j", { target: side });
    m.key("k", { target: side });
    m.key("G", { target: side });
    m.key("g", { target: side });
    m.key("/", { target: side });
    m.patch();

    const filter = findAll(m.root, "input").find((i) => hasClass(i, "ai-side-filter"))!;
    filter.props.onInput({ currentTarget: { value: "Beta" } });
    expect(textOf(side)).toContain("Beta deploy");
    m.key("ArrowDown", { target: filter });
    m.key("ArrowUp", { target: filter });
    m.key("Enter", { target: filter });
    m.key("Enter", { target: side }); // opens Beta deploy
    await Promise.resolve();
    expect(m.st.store.open).toHaveBeenCalledWith("c2");

    // filter with no match + Escape
    m.key("/", { target: side });
    m.patch();
    const filter2 = findAll(m.root, "input").find((i) => hasClass(i, "ai-side-filter"))!;
    filter2.props.onInput({ currentTarget: { value: "zzzzz" } });
    expect(textOf(side)).toContain("no match");
    m.key("Escape", { target: filter2 });
    m.key("Tab", { target: side });
    side.props["on:focusout"]({ relatedTarget: null });

    // click "+ New conversation" and existing row
    const rows = walk(side).filter((n) => hasClass(n, "ai-side-row"));
    rows[0]!.props.onMouseDown({ preventDefault: vi.fn() });
    rows[0]!.props.onClick();
    expect(m.st.store.newConversation).toHaveBeenCalled();
    rows[1]!.props.onClick();

    m.dispose();
  });

  it("covers remaining Conversation keyboard, popup, history, picker, sidebar, proposal, and transcript edge cases", async () => {
    let failList = false;
    const now = Date.now();
    const convs: ConversationSummary[] = [
      { id: "c1", title: "Alpha pod", updated: new Date(now - 1000).toISOString(), model: "openai/gpt-4" },
      { id: "c2", title: "Alpha node", updated: new Date(now - 2000).toISOString(), model: "openai/gpt-4" },
    ];
    vi.stubGlobal("fetch", async () =>
      failList
        ? new Response(JSON.stringify({ error: { code: "err", message: "boom" } }), { status: 500 })
        : new Response(JSON.stringify({ conversations: convs }), { status: 200 }),
    );

    // 1) Long transcript (> 500 items) shows "... N earlier items are not shown"
    const manyItems = Array.from({ length: 600 }, (_, i) => ({ kind: "note" as const, text: `n${i}` }));
    const m = mountConv({ mode: "panel", state: { conv: "c1", items: manyItems } });
    m.patch();
    expect(textOf(m.root)).toContain("earlier items are not shown");

    // 2) onKey guards: defaultPrevented, isComposing, outside panel
    m.key("a", { defaultPrevented: true });
    m.key("a", { isComposing: true });
    m.key("a"); // outside panel -> ignored

    // Focus inside twice (setInsideNow early return when already true) + focusout to inside node
    m.focusInside();
    m.focusInside();
    const rootDiv = walk(m.root).find((n) => hasClass(n, "ai-root"))! as any;
    const ta = m.textarea()!;
    rootDiv.contains = (x: unknown) => x === ta;
    rootDiv.dispatchEvent?.({ type: "focusout", relatedTarget: ta });

    // 3) clickToInput with active text selection returns early; also when picking / histOpen / proposal
    const origGetSel = window.getSelection;
    (window as any).getSelection = () => ({ isCollapsed: false, toString: () => "selected text" });
    rootDiv.props.onClick({ target: rootDiv });
    (window as any).getSelection = origGetSel;

    // 4) Slash popup: ArrowDown to row 1 (scrollIntoView effect) + Enter on runnable command (/help)
    m.type("/help");
    m.patch();
    m.key("ArrowDown", { target: ta });
    await Promise.resolve();
    m.key("Enter", { target: ta });
    expect(walk(m.root).some((n) => hasClass(n, "ai-help"))).toBe(true);

    // 5) @ mention MAX_MENTIONS limit in pickMention
    m.type("@pod/a @pod/b @pod/c @pod/d @pod/e @pod/f");
    m.patch();
    // Open history (empty list first -> Enter and d on empty list hit !c guards), then Escape
    failList = true;
    m.type("/history");
    m.key("Escape", { target: ta });
    m.key("Enter", { target: ta });
    await vi.waitFor(() => expect(walk(m.root).some((n) => hasClass(n, "ai-hist"))).toBe(true));
    m.key("j", { ctrlKey: true }); // ctrlKey ignored in histOpen
    m.key("x"); // unhandled key in histOpen
    m.key("Enter"); // empty hist -> !c guard
    m.key("d"); // empty hist -> !c guard
    // clickToInput while histOpen returns early
    rootDiv.props.onClick({ target: rootDiv });
    // Close history via MenuBox close button
    const closeHist = walk(m.root).find((n) => hasClass(n, "ai-hist"));
    const closeHistBtn = closeHist && findAll(closeHist, "button").find((b) => hasClass(b, "menu-close"));
    closeHistBtn?.props.onClick?.();
    m.key("Escape");

    // Open history with 2 items, click item when st.open throws -> shows error
    failList = false;
    let rejectOpen!: (e: Error) => void;
    const openDone = new Promise<void>((_, reject) => {
      rejectOpen = reject;
    });
    (m.st.store.open as any).mockReturnValueOnce(openDone);
    m.type("/history");
    m.key("Escape", { target: ta });
    m.key("Enter", { target: ta });
    await vi.waitFor(() => expect(textOf(m.root)).toContain("Alpha node"), { timeout: 5000 });
    const histItems = walk(m.root).filter((n) => hasClass(n, "ai-hist-item"));
    const alphaNode = histItems.find((n) => textOf(n).includes("Alpha node"))!;
    alphaNode.props.onClick();
    rejectOpen(new Error("open failed"));
    await openDone.catch(() => {});
    for (let i = 0; i < 4; i++) await Promise.resolve();
    expect(textOf(m.root)).toContain("open failed");

    // 6) Model picker: ctrlKey, unhandled key, Enter, click item, and close button
    m.type("/model");
    m.key("Escape", { target: ta });
    m.key("Enter", { target: ta });
    expect(walk(m.root).some((n) => hasClass(n, "ai-models"))).toBe(true);
    m.key("j", { ctrlKey: true });
    m.key("z"); // unhandled key
    m.key("Enter"); // chooses current model
    expect(walk(m.root).some((n) => hasClass(n, "ai-models"))).toBe(false);

    // Reopen model picker and click an option directly + close via onClose
    m.type("/model");
    m.key("Escape", { target: ta });
    m.key("Enter", { target: ta });
    const mItems = walk(m.root).filter((n) => hasClass(n, "ai-model-item"));
    mItems[0]!.props.onClick();
    m.type("/model");
    m.key("Escape", { target: ta });
    m.key("Enter", { target: ta });
    const pickBox = walk(m.root).find((n) => hasClass(n, "ai-models"))!;
    findAll(pickBox, "button").find((b) => hasClass(b, "menu-close"))?.props.onClick?.();
    m.key("Escape");

    // 7) Tool row Enter / Space passthrough in onKey
    const fakeToolRow = createNode("div") as any;
    fakeToolRow.classList = { contains: (c: string) => c === "ai-tool-row" };
    m.key("Enter", { target: fakeToolRow });
    m.key(" ", { target: fakeToolRow });

    // 8) Proposal arrival without typeName focuses root when draft is empty; force with no proposal/conflict
    m.type("");
    m.st.setState((s) => ({
      ...s,
      waiting: "proposal",
      items: [
        ...s.items,
        {
          kind: "proposal",
          proposal: {
            id: "p-focus",
            kind: "restart",
            gvr: "apps/v1/deployments",
            namespace: "shop",
            name: "web",
            reason: "r",
            risk: "low",
            undo: "u",
            executable: true,
            typeName: false,
            expires: new Date(Date.now() + 60_000).toISOString(),
          },
        },
      ],
    }));
    await Promise.resolve();
    // force ("f") immediately is blocked by tooSoon or no conflict
    m.key("f");

    // 9) Full-screen sidebar: loadSide error, fuzzy sort with 2 matches, ctrlKey, filter typing, Escape with filter, openFromSide(0) and already-open conv
    failList = true;
    const mFull = mountConv({ mode: "full", state: { conv: "c1" } });
    await Promise.resolve();
    await Promise.resolve();
    mFull.dispose();

    failList = false;
    const mFull2 = mountConv({ mode: "full", state: { conv: "c1" } });
    await vi.waitFor(() => expect(textOf(mFull2.root)).toContain("Alpha pod"));
    mFull2.patch();
    const side = walk(mFull2.root).find((n) => hasClass(n, "ai-side"))!;
    mFull2.key("j", { target: side, ctrlKey: true }); // ignored
    mFull2.key("/", { target: side });
    mFull2.patch();
    const filt = findAll(mFull2.root, "input").find((i) => hasClass(i, "ai-side-filter"))!;
    filt.props.onInput({ currentTarget: { value: "Alpha" } }); // matches both -> exercises sort comparator
    mFull2.key("x", { target: filt }); // typing in filter returns early
    mFull2.key("Enter", { target: filt });
    mFull2.key("Escape", { target: side }); // clears sideQ when sideQ !== null
    mFull2.key("g", { target: side });
    mFull2.key("Enter", { target: side }); // at === 0 -> newFromSide
    mFull2.key("j", { target: side });
    mFull2.key("Enter", { target: side }); // c1 === conv -> focusInput

    // Sidebar error shows error + retry button instead of swallowing and wiping to Conversations (0)
    mFull2.key("G", { target: side }); // sideAt = 2
    failList = true;
    mFull2.st.setState((s) => ({ ...s, running: true }));
    mFull2.st.setState((s) => ({ ...s, running: false }));
    await vi.waitFor(() => expect(textOf(side)).toContain("cannot load conversations"), { timeout: 5000 });
    // Clicking retry reloads; an empty response yields Conversations (0) and Enter at sideAt=2 is a safe no-op
    failList = false;
    convs.length = 0;
    const retrySideBtn = findAll(side, "button").find((b) => hasClass(b, "ai-retry"))!;
    retrySideBtn.props.onClick();
    await vi.waitFor(() => expect(textOf(side)).toContain("Conversations (0)"), { timeout: 5000 });
    mFull2.key("Enter", { target: side });

    mFull2.dispose();
    m.dispose();
  });

  it("covers slash scrollIntoView, mention MAX_MENTIONS, keyboard shortcuts (a/ctrl-c/x/shift-tab), proposal buttons, and MenuBox backdrop close", async () => {
    const convs: ConversationSummary[] = [
      { id: "c1", title: "Alpha pod", updated: new Date().toISOString(), model: "openai/gpt-4" },
    ];
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ conversations: convs }), { status: 200 }));

    const m = mountConv({
      mode: "panel",
      state: {
        conv: "c1",
        items: [
          {
            kind: "proposal",
            proposal: {
              id: "p1",
              kind: "apply",
              gvr: "apps/v1/deployments",
              namespace: "shop",
              name: "web",
              before: "a: 1\n",
              after: "a: 2\n",
              reason: "r",
              risk: "low",
              undo: "u",
              executable: true,
              typeName: false,
              expires: new Date(Date.now() + 60_000).toISOString(),
            },
          },
        ],
        waiting: "proposal",
      },
    });
    m.focusInside();
    m.patch();
    const ta = m.textarea()!;

    // 1) ProposalCard buttons: Confirm, Reject, and Force apply (when conflict exists)
    const propBtns = () => walk(m.root).filter((n) => n.tag === "button");
    propBtns().find((b) => textOf(b).includes("Confirm"))!.props.onClick();
    propBtns().find((b) => textOf(b).includes("Reject"))!.props.onClick();
    m.st.setConflicts({ p1: "conflict" });
    propBtns().find((b) => textOf(b).includes("Force apply"))!.props.onClick();

    // 2) Slash popup with multiple rows -> ArrowDown hits scrollIntoView on row 1 (line 380)
    m.type("/");
    m.patch();
    const slashList = walk(m.root).find((n) => hasClass(n, "ai-slash-list"))! as any;
    const selRow = { scrollIntoView: vi.fn() };
    slashList.querySelector = () => selRow;
    m.key("ArrowDown", { target: ta });
    await Promise.resolve();
    expect(selRow.scrollIntoView).toHaveBeenCalled();
    m.key("Escape", { target: ta });

    // 3) Keyboard shortcuts when not typing: other input target (833), unbound key (852), a (close 861), ctrl-c (stop 863), x (chip 890), shift-tab with 1 model (929)
    const otherInput = createNode("input") as any;
    otherInput.tagName = "INPUT";
    m.key("j", { target: otherInput });
    m.key("?"); // unbound -> !cmd
    m.key("a"); // close
    expect(m.callbacks.onClose).toHaveBeenCalled();
    m.st.setState((s) => ({ ...s, running: true }));
    m.key("c", { ctrlKey: true }); // stop
    expect(m.st.store.stop).toHaveBeenCalled();
    m.st.setState((s) => ({ ...s, running: false }));
    m.key("x"); // dismiss chip
    m.key("x"); // chip already dismissed
    m.st.setInfo({ ...INFO, models: [INFO.models[0]!] });
    m.key("Tab", { shiftKey: true }); // cycleModel with < 2 models

    // 4) History & Model picker MenuBox onClose (via backdrop or Escape) and hist item onMouseDown
    m.type("/history");
    m.key("Escape", { target: ta });
    m.key("Enter", { target: ta });
    await vi.waitFor(() => expect(textOf(m.root)).toContain("Alpha pod"));
    const histItem = walk(m.root).find((n) => hasClass(n, "ai-hist-item"))!;
    histItem.props.onMouseDown({ preventDefault: vi.fn() });
    const histClose = walk(m.root).find((n) => hasClass(n, "ai-hist"))!;
    // The close button; a row's ✎ and ✕ have their own tests (they ask or edit in place).
    findAll(histClose, "button").filter((b) => b.props["aria-label"] !== "Rename" && b.props["aria-label"] !== "Delete").forEach((b) => b.props.onClick?.());
    m.key("Escape");

    m.type("/model");
    m.key("Escape", { target: ta });
    m.key("Enter", { target: ta });
    const pickClose = walk(m.root).find((n) => hasClass(n, "ai-models"))!;
    findAll(pickClose, "button").forEach((b) => b.props.onClick?.());
    m.key("Escape");

    // 5) Full-screen sidebar: Enter on already-open conv (c1 === conv -> focusInput, line 612)
    const mFull = mountConv({ mode: "full", state: { conv: "c1" } });
    await vi.waitFor(() => expect(textOf(mFull.root)).toContain("Alpha pod"));
    mFull.patch();
    const side = walk(mFull.root).find((n) => hasClass(n, "ai-side"))!;
    mFull.key("j", { target: side });
    mFull.key("Enter", { target: side }); // c1 === conv -> focusInput
    mFull.dispose();

    m.dispose();
  });
});

describe("Conversation: the object link of a proposal", () => {
  beforeEach(() => {
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ conversations: [] }), { status: 200 }));
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("opens the object of the card clicked, also on a decided card and with another one pending", () => {
    const old: Card = { ...CARD, id: "old-1", name: "old-cfg" };
    const cur: Card = { ...CARD, id: "cur-1", name: "new-cfg" };
    const m = mountConv({
      state: { conv: "c1", waiting: "proposal", items: [{ kind: "proposal", proposal: old, outcome: "done" }, { kind: "proposal", proposal: cur }] },
    });
    const links = findAll(m.root, "button").filter((b) => hasClass(b, "ai-card-target"));
    expect(links).toHaveLength(2);
    links[0]!.props.onClick();
    expect(m.callbacks.open).toHaveBeenLastCalledWith(expect.objectContaining({ name: "old-cfg", ns: "default" }));
    links[1]!.props.onClick();
    expect(m.callbacks.open).toHaveBeenLastCalledWith(expect.objectContaining({ name: "new-cfg" }));

    // nothing pending: the decided card still opens its object
    m.st.setState((s) => ({ ...s, waiting: "" }));
    m.callbacks.open.mockClear();
    findAll(m.root, "button").filter((b) => hasClass(b, "ai-card-target"))[0]!.props.onClick();
    expect(m.callbacks.open).toHaveBeenCalledWith(expect.objectContaining({ name: "old-cfg" }));
    m.dispose();
  });
});

describe("Conversation: less common turns", () => {
  const flush = async () => {
    for (let i = 0; i < 10; i++) await Promise.resolve();
  };
  const byClass = (root: Node, cls: string) => walk(root).filter((n) => hasClass(n, cls));
  beforeEach(() => {
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ conversations: [] }), { status: 200 }));
  });
  afterEach(() => {
    apiHook.list = null;
    apiHook.del = null;
    apiHook.rename = null;
    menuHook.last = null;
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("says what administrators can read of the questions, and nothing at off", () => {
    const text = (questionLog?: string) => {
      const m = mountConv({ info: { ...INFO, questionLog } });
      const t = textOf(m.root);
      m.dispose();
      return t;
    };
    expect(text("refused")).toContain("Administrators can read questions the assistant refused.");
    expect(text("all")).toContain("Administrators can read the questions you ask the assistant.");
    expect(text("off")).not.toContain("Administrators can read");
    expect(text()).not.toContain("Administrators can read");
  });

  it("without a provider there is no input: the keys that would fill or empty it change only the draft", async () => {
    prefillAssistant("@po");
    const m = mountConv({ info: { models: [], readOnly: false, toolCallsPerTurn: 0, userKeys: false } });
    m.focusInside();
    await flush();
    expect(m.textarea()).toBeUndefined();
    expect(textOf(m.root)).toContain("No AI provider");
    // the prefill was taken (once) although there is nowhere to show it
    expect(prefillText()).toBeNull();
    // Enter in the mention list with the "input" (none) as the target: accepts the kind in the draft
    expect(m.key("Enter", { target: undefined }).preventDefault).toHaveBeenCalled();
    // ctrl-c with a draft and the "input" (none) as the target: clears the draft
    expect(m.key("c", { ctrlKey: true, target: undefined }).preventDefault).toHaveBeenCalled();
    // alt-1 on the welcome screen fills the draft; alt-6 has no starter in the panel and does nothing
    expect(m.key("1", { altKey: true, code: "Digit1" }).preventDefault).toHaveBeenCalled();
    expect(m.key("6", { altKey: true, code: "Digit6" }).preventDefault).not.toHaveBeenCalled();
    // ctrl-l: a new conversation
    m.key("l", { ctrlKey: true });
    expect(m.st.store.newConversation).toHaveBeenCalledTimes(1);
    // m opens the (empty) model list; Enter picks nothing and closes it
    m.key("m");
    m.key("Enter");
    expect(m.st.store.setModel).not.toHaveBeenCalled();
    m.dispose();
  });

  it("without a provider the scroll keys do nothing (there is no transcript to scroll)", () => {
    const m = mountConv({ info: { models: [], readOnly: false, toolCallsPerTurn: 0, userKeys: false } });
    m.focusInside();
    for (const k of ["j", "k", "G", "g", "PageUp"]) expect(() => m.key(k)).not.toThrow();
    m.dispose();
  });

  it("before the server answers the focus goes to the panel, and keys other than Esc are left alone", async () => {
    const m = mountConv({ info: undefined });
    await flush();
    expect((m.aiRoot() as any).focus).toHaveBeenCalled();
    m.focusInside();
    expect(m.key("j").preventDefault).not.toHaveBeenCalled();
    expect(m.callbacks.onClose).not.toHaveBeenCalled();
    // focus moving to another element inside the panel keeps it "inside"
    m.callbacks.onFocusChange.mockClear();
    m.focusOut(m.logEl() ?? m.aiRoot());
    expect(m.callbacks.onFocusChange).not.toHaveBeenCalled();
    m.dispose();
  });

  it("without a registry, a context or a namespace: plain questions, plain tool lines and cards without links", async () => {
    const m = mountConv({
      reg: null,
      context: null,
      state: {
        conv: "c1",
        items: [
          { kind: "user" },
          { kind: "text" },
          { kind: "tool", tool: { call: "a", name: "ask_user", target: "a question", state: "ok" } },
          { kind: "tool", tool: { call: "p", name: "propose_action", target: "a change", state: "ok" } },
          { kind: "proposal", proposal: CARD, outcome: "rejected" },
          { kind: "note" },
          { kind: "notice" },
          { kind: "sys" },
          { kind: "summary", text: "done", tone: "ok" },
        ],
      },
    });
    m.focusInside();
    byClass(m.root, "ai-steps-head")[0]!.props.onClick();
    const text = textOf(m.root);
    expect(text).toContain("a question");
    expect(text).not.toContain("reading a question");
    expect(text).not.toContain("read a change");
    expect(byClass(m.root, "ai-card-target").every((n) => n.tag !== "button")).toBe(true);
    // the closing line is the text before the summary; it has no words
    m.type("/copy");
    m.key("Enter", { target: m.textarea() });
    expect(textOf(m.root)).toContain("there is no answer to copy yet");
    // a question: nothing to mention, no chip
    m.type("why @pod/web-1");
    m.key("Enter", { target: m.textarea() });
    expect(m.st.store.ask).toHaveBeenCalledWith("why @pod/web-1", undefined, []);
    m.type("/context");
    m.key("Enter", { target: m.textarea() });
    m.patch();
    expect(textOf(m.root)).toContain("no context: nothing is selected");
    // a tool line click on its link does not fold it
    const row = byClass(m.root, "ai-tool-row")[0]!;
    const before = row.props["aria-expanded"];
    row.props.onClick({ target: { closest: () => ({}) } });
    m.patch();
    expect(byClass(m.root, "ai-tool-row")[0]!.props["aria-expanded"]).toBe(before);
    m.dispose();
  });

  it("shows the steps while the turn runs, folds them into one line when it ends, and t opens them all", () => {
    const m = mountConv({
      state: {
        conv: "c1",
        running: true,
        turn: { t0: Date.now(), last: Date.now(), chars: 0 },
        items: [
          { kind: "user", text: "why" },
          { kind: "text", text: "Let me look." },
          { kind: "tool", tool: { call: "a", name: "events", target: "events in shop", state: "ok" } },
          { kind: "tool", tool: { call: "b", name: "list", target: "pods in shop", state: "ok" } },
        ],
      },
    });
    m.focusInside();
    const heads = () => byClass(m.root, "ai-steps-head");
    expect(heads()).toHaveLength(1);
    expect(byClass(m.root, "ai-tool-row")).toHaveLength(2);
    // folded and opened again by hand while it runs
    heads()[0]!.props.onClick();
    expect(byClass(m.root, "ai-tool-row")).toHaveLength(0);
    heads()[0]!.props.onClick();
    expect(byClass(m.root, "ai-tool-row")).toHaveLength(2);
    m.st.setState((s) => ({ ...s, running: false, turn: null, items: [...s.items, { kind: "text", text: "The answer." }, { kind: "summary", text: "Worked for 2s", tone: "ok" }] }));
    expect(byClass(m.root, "ai-tool-row")).toHaveLength(0);
    expect(heads()).toHaveLength(1);
    expect(textOf(m.root)).not.toContain("Let me look.");
    expect(textOf(m.root)).toContain("The answer.");
    m.key("t");
    expect(byClass(m.root, "ai-tool-detail")).toHaveLength(2);
    m.key("t");
    expect(byClass(m.root, "ai-tool-row")).toHaveLength(0);
    m.dispose();
  });

  it("a question waiting without its card says only to type; less motion keeps the spinner still", () => {
    const m = mountConv({ state: { conv: "c1", waiting: "question", items: [{ kind: "user", text: "hi" }] } });
    expect((m.textarea() as any).props.placeholder).toBe("type your answer");
    m.env.reduced = true;
    m.st.setState((s) => ({ ...s, waiting: "", running: true, turn: { t0: Date.now() } as any }));
    m.patch();
    const spin = byClass(m.root, "ai-spin")[0]!;
    const first = textOf(spin);
    expect(byClass(m.root, "ai-live")).toHaveLength(1);
    expect(textOf(byClass(m.root, "ai-spin")[0]!)).toBe(first);
    m.dispose();
  });

  it("/context on a cluster-wide view, dropped, dropped again and asked about", async () => {
    const m = mountConv({ context: { gvr: "", namespace: "", name: "", view: "overview" } as ViewContext });
    m.focusInside();
    const run = (c: string) => {
      m.type(c);
      m.key("Enter", { target: m.textarea() });
      m.patch();
    };
    run("/context");
    expect(textOf(m.root)).toContain("context: cluster · overview");
    run("/context off");
    run("/context off");
    expect(textOf(m.root)).toContain("context dropped");
    run("/context");
    expect(textOf(m.root)).toContain("context is off: /context on restores it");
    m.dispose();
  });

  it("mentions with no namespace anywhere, cluster-wide kinds, and object lists that are large or odd", () => {
    let feed: ((f: any) => void) | undefined;
    const listObjects = vi.fn((_g: string, _n: string, cb: (f: any) => void) => ((feed = cb), () => {}));
    const m = mountConv({ noNamespaces: true, noNs: true, listObjects });
    m.focusInside();
    m.type("/ns ");
    expect(walk(m.root).some((n) => hasClass(n, "ai-slash-list"))).toBe(true);
    m.type("@node/");
    expect(listObjects).toHaveBeenLastCalledWith("v1/nodes", "", expect.any(Function));
    expect(textOf(m.root)).toContain("Node");
    expect(textOf(byClass(m.root, "mt-name")[0]!)).toBe("Nodes");
    m.type("@pod/");
    expect(listObjects).toHaveBeenLastCalledWith("v1/pods", "", expect.any(Function));
    expect(textOf(byClass(m.root, "mt-name")[0]!)).toBe("Pods in all namespaces");
    const rows = Array.from({ length: 5001 }, (_, i) => ({ uid: `u${i}`, ns: "a", name: `p${String(i).padStart(5, "0")}` }));
    feed!({ t: "rows", rows, more: false });
    feed!({ t: "diff", add: [{ uid: "x", ns: "a", name: "late" }] });
    feed!({ t: "diff" });
    feed!({ t: "cols", cols: [] });
    m.patch();
    expect(textOf(m.root)).not.toContain("late");
    m.dispose();
  });

  it("picking a sixth mention from the list says the limit", () => {
    let feed: ((f: any) => void) | undefined;
    const listObjects = vi.fn((_g: string, _n: string, cb: (f: any) => void) => ((feed = cb), () => {}));
    const m = mountConv({ listObjects });
    m.focusInside();
    m.type("@pod/a @pod/b @pod/c @pod/d @pod/e @pod/");
    feed!({ t: "rows", rows: [{ uid: "1", ns: "shop", name: "web-1" }], more: false });
    m.patch();
    const ta = m.textarea()!;
    m.key("Enter", { target: ta });
    expect(textOf(m.root)).toContain("5 mentions at most per question");
    expect((ta as any).props.value).toBe("@pod/a @pod/b @pod/c @pod/d @pod/e @pod/");
    m.dispose();
  });

  it("keys in an open list that it does not take, in the name field, and q with nothing selected", () => {
    const named: Card = { ...CARD, id: "named-1", typeName: true };
    const m = mountConv();
    m.focusInside();
    const ta = m.textarea()!;
    m.type("/");
    expect(m.key("x", { ctrlKey: true, target: ta }).preventDefault).not.toHaveBeenCalled();
    expect(m.key("a", { target: ta }).preventDefault).not.toHaveBeenCalled();
    m.type("");
    m.key("q");
    expect(byClass(m.root, "ai-quote")).toHaveLength(0);
    m.st.setState((s) => ({ ...s, conv: "c1", waiting: "proposal", items: [{ kind: "proposal", proposal: named }] }));
    m.patch();
    const name = byClass(m.root, "ai-name")[0]!;
    expect(name).toBeDefined();
    expect(m.key("x", { target: name }).preventDefault).not.toHaveBeenCalled();
    m.dispose();
  });

  it("Shift-Tab stays on the only usable model", () => {
    const m = mountConv({ info: { ...INFO, models: [MODELS[0]!, MODELS[2]!] } });
    m.focusInside();
    m.key("Tab", { shiftKey: true });
    expect(m.st.store.setModel).not.toHaveBeenCalled();
    m.dispose();
  });

  it("a card seen long ago is armed at once; an expired one says so; a held y on a new card is quiet", async () => {
    vi.useFakeTimers();
    const old: Card = { ...CARD, id: "seen-long-ago", expires: new Date(Date.now() - 1000).toISOString() };
    const m = mountConv();
    m.focusInside();
    m.type("draft stays");
    (m.aiRoot() as any).focus.mockClear();
    m.st.setState((s) => ({ ...s, conv: "c1", waiting: "proposal", items: [{ kind: "proposal", proposal: old }] }));
    await vi.advanceTimersByTimeAsync(0);
    // the draft is kept: the focus stays where it is
    expect((m.aiRoot() as any).focus).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(10_000);
    m.st.setState((s) => ({ ...s, waiting: "", items: [] }));
    m.st.setState((s) => ({ ...s, waiting: "proposal", items: [{ kind: "proposal", proposal: old }] }));
    m.patch();
    m.key("y");
    expect(textOf(m.root)).toContain("this proposal has expired");
    expect(m.st.store.confirm).not.toHaveBeenCalled();

    const fresh: Card = { ...CARD, id: "brand-new-card" };
    m.st.setState((s) => ({ ...s, items: [{ kind: "proposal", proposal: fresh }] }));
    m.patch();
    m.key("y", { repeat: true });
    expect(textOf(m.root)).not.toContain("just appeared");
    expect(m.st.store.confirm).not.toHaveBeenCalled();
    m.dispose();
  });

  it("history and side lists: missing lists, the current one, deletes, failures that are not errors, untitled rows", async () => {
    const t = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
    const convs: ConversationSummary[] = [
      { id: "c1", title: "", updated: t(1), model: "openai/gpt-4" },
      { id: "c2", title: "Other", updated: t(2), model: "openai/gpt-4" },
    ];
    // the welcome screen: no list in the answer, then an open that fails with a bare value
    apiHook.list = async () => ({});
    const w = mountConv();
    await flush();
    apiHook.list = async () => ({ conversations: convs });
    w.dispose();
    const m = mountConv();
    m.focusInside();
    await vi.waitFor(() => expect(byClass(m.root, "ai-rec").length).toBe(2));
    expect(textOf(m.root)).toContain("(untitled)");
    (m.st.store.open as any).mockRejectedValueOnce("gone");
    byClass(m.root, "ai-rec")[0]!.props.onClick();
    await flush();
    m.patch();
    expect(textOf(m.root)).toContain("cannot open that conversation: gone");

    const run = async (c: string) => {
      m.type(c);
      m.key("Enter", { target: m.textarea() });
      await flush();
      m.patch();
    };
    m.st.setState((s) => ({ ...s, conv: "c1" }));
    await run("/history");
    expect(textOf(m.root)).toContain("* (untitled)");
    // Enter on the current one: nothing to open
    m.key("Enter");
    await flush();
    expect(m.st.store.open).toHaveBeenCalledTimes(1);
    await run("/history");
    m.key("j");
    (m.st.store.open as any).mockRejectedValueOnce("gone again");
    m.key("Enter");
    await flush();
    m.patch();
    expect(textOf(m.root)).toContain("cannot open that conversation: gone again");
    await run("/history");
    m.key("j");
    apiHook.del = async () => ({});
    m.key("d");
    expect(textOf(m.root)).toContain("Delete Other?"); // d asks first
    confirmDelete(m.root);
    await flush();
    m.patch();
    expect(m.st.store.newConversation).not.toHaveBeenCalled();
    expect(byClass(m.root, "ai-hist-item").map((n) => textOf(n))).toEqual([expect.stringContaining("(untitled)")]);
    apiHook.del = async () => Promise.reject("locked");
    m.key("d");
    confirmDelete(m.root);
    await flush();
    m.patch();
    expect(textOf(m.root)).toContain("cannot delete it: locked");
    m.key("Escape");
    apiHook.list = async () => ({});
    await run("/history");
    expect(textOf(m.root)).toContain("no conversations");
    m.key("Escape");
    apiHook.list = async () => Promise.reject("offline");
    await run("/history");
    expect(textOf(m.root)).toContain("cannot read the conversations: offline");
    m.key("Escape");
    // the model name and its list ignore the mouse press
    const pd = vi.fn();
    byClass(m.root, "ai-model")[0]!.props.onMouseDown({ preventDefault: pd });
    expect(pd).toHaveBeenCalled();
    m.dispose();
  });

  it("the full-screen list: no list in the answer, the current row, untitled filtering, Enter on no match, other keys", async () => {
    apiHook.list = async () => ({});
    const f0 = mountConv({ mode: "full" });
    await flush();
    f0.patch();
    expect(textOf(f0.root)).toContain("Conversations (0)");
    f0.focusInside();
    f0.key("Tab");
    await flush();
    f0.dispose();

    apiHook.list = async () => ({
      conversations: [
        { id: "c1", title: "", updated: new Date().toISOString(), model: "openai/gpt-4" },
        { id: "c2", title: "alpha", updated: new Date(Date.now() - 1000).toISOString(), model: "openai/gpt-4" },
      ],
    });
    const m = mountConv({ mode: "full", state: { conv: "c1" } });
    m.focusInside();
    await vi.waitFor(() => {
      m.patch();
      expect(textOf(m.root)).toContain("Conversations (2)");
    });
    expect(textOf(byClass(m.root, "ai-side")[0]!)).toContain("(untitled)");
    // Tab from the input: the list, on the current conversation
    m.key("Tab");
    await flush();
    m.patch();
    const side = byClass(m.root, "ai-side")[0]!;
    side.props["on:focusin"]?.();
    m.patch();
    expect(byClass(m.root, "ai-side-row").findIndex((n) => hasClass(n, "sel") || n.props.classList?.sel)).toBe(1);
    const pd = vi.fn();
    byClass(m.root, "ai-side-new")[0]!.props.onMouseDown({ preventDefault: pd });
    expect(pd).toHaveBeenCalled();
    byClass(m.root, "ai-side-row")[1]!.props.onMouseDown({ preventDefault: pd });
    expect(pd).toHaveBeenCalledTimes(2);
    // a key the list does not use
    expect(m.key("x", { target: side }).preventDefault).not.toHaveBeenCalled();
    // filter: the untitled row has no letters to match
    m.key("/", { target: side });
    await flush();
    m.patch();
    const filter = byClass(m.root, "ai-side-filter")[0]!;
    filter.props.onInput({ currentTarget: { value: "a" } });
    m.patch();
    expect(byClass(m.root, "ai-side-row")).toHaveLength(2);
    filter.props.onInput({ currentTarget: { value: "zzz" } });
    m.patch();
    expect(textOf(m.root)).toContain("no match");
    m.key("Enter", { target: byClass(m.root, "ai-side-filter")[0]! });
    m.patch();
    expect(byClass(m.root, "ai-side-row").findIndex((n) => n.props.classList?.sel)).toBe(0);
    m.dispose();
  });

  it("the quote button reads the transcript when the selection changes", () => {
    const m = mountConv({ state: { conv: "c1", items: [{ kind: "text", text: "some answer" }] } });
    const before = byClass(m.root, "ai-cite-btn").length;
    m.env.docListeners.get("selectionchange")?.forEach((fn) => fn({}));
    m.patch();
    expect(byClass(m.root, "ai-cite-btn")).toHaveLength(before);
    m.dispose();
  });

  it("closes /help with Escape and with its close button", async () => {
    const m = mountConv();
    m.focusInside();
    const run = async (cmd: string) => {
      m.type(cmd);
      m.key("Enter", { target: m.textarea() });
      await flush();
      m.patch();
    };
    await run("/help");
    expect(byClass(m.root, "ai-help")).toHaveLength(1);

    // Escape closes the help note
    const esc = m.key("Escape", { target: m.textarea() });
    expect(esc.preventDefault).toHaveBeenCalled();
    m.patch();
    expect(byClass(m.root, "ai-help")).toHaveLength(0);

    // Open /help again and close via the close button
    await run("/help");
    const closeBtn = byClass(m.root, "ai-help-close")[0]!;
    const pd = vi.fn();
    closeBtn.props.onMouseDown({ preventDefault: pd });
    expect(pd).toHaveBeenCalled();
    const sp = vi.fn();
    closeBtn.props.onClick({ stopPropagation: sp });
    expect(sp).toHaveBeenCalled();
    m.patch();
    expect(byClass(m.root, "ai-help")).toHaveLength(0);
    m.dispose();
  });

  it("removes a 404 conversation when opening fails and clears the flash note after 4s", async () => {
    vi.useFakeTimers();
    try {
      const now = Date.now();
      const convs: ConversationSummary[] = [
        { id: "c1", title: "Gone", updated: new Date(now - 1000).toISOString(), model: "openai/gpt-4" },
        { id: "c2", title: "Keep", updated: new Date(now - 2000).toISOString(), model: "openai/gpt-4" },
      ];
      apiHook.list = async () => ({ conversations: convs });
      const m = mountConv({ mode: "full" });
      m.focusInside();
      await flush();
      m.patch();
      expect(byClass(m.root, "ai-side-row")).toHaveLength(3);

      (m.st.store.open as any).mockRejectedValueOnce(new ApiError(404, "not_found", "missing"));
      byClass(m.root, "ai-side-row")[1]!.props.onClick();
      await flush();
      m.patch();
      expect(byClass(m.root, "ai-side-row")).toHaveLength(2);
      expect(textOf(m.root)).toContain("That conversation no longer exists");

      vi.advanceTimersByTime(4000);
      m.patch();
      expect(textOf(m.root)).not.toContain("That conversation no longer exists");
      m.dispose();
    } finally {
      vi.useRealTimers();
    }
  });

  it("supports inline rename, delete, cancel, and context menus in full-screen sidebar and /history", async () => {
    const convs: ConversationSummary[] = [
      { id: "c1", title: "First", updated: new Date().toISOString(), model: "openai/gpt-4" },
      { id: "c2", title: "", updated: new Date(Date.now() - 1000).toISOString(), model: "openai/gpt-4" },
      { id: "c3", title: "Third", updated: new Date(Date.now() - 2000).toISOString(), model: "openai/gpt-4" },
    ];
    apiHook.list = async () => ({ conversations: convs });
    const m = mountConv({ mode: "full", state: { conv: "c1" } });
    m.focusInside();
    await flush();
    m.patch();

    const side = byClass(m.root, "ai-side")[0]!;
    side.props["on:focusin"]?.();

    // Pressing r or d on row 0 ("New conversation") does nothing
    m.key("g", { target: side });
    expect(m.key("r", { target: side }).preventDefault).not.toHaveBeenCalled();
    expect(m.key("d", { target: side }).preventDefault).not.toHaveBeenCalled();

    // Move to row 1 ("First") and press r to start inline rename
    m.key("j", { target: side });
    m.key("r", { target: side });
    await flush();
    m.patch();
    let inp = byClass(m.root, "ai-rename")[0]! as any;
    expect(inp).toBeDefined();
    expect(inp.focus).toHaveBeenCalled();
    expect(inp.select).toHaveBeenCalled();

    // Global onKey ignores keys targeting .ai-rename
    expect(m.key("x", { target: inp }).preventDefault).not.toHaveBeenCalled();

    // Click inside rename field stops propagation; composing Enter is ignored; non-Enter/Esc key ignored
    const sp = vi.fn();
    inp.props.onClick({ stopPropagation: sp });
    expect(sp).toHaveBeenCalled();
    inp.props.onKeyDown({ key: "Enter", isComposing: true, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    inp.props.onKeyDown({ key: "a", isComposing: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });

    // Empty title shows validation error; typing clears error
    inp.props.onInput({ currentTarget: { value: "   " } });
    inp.props.onKeyDown({ key: "Enter", isComposing: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    await flush();
    m.patch();
    expect(byClass(m.root, "ai-rename-err")).toHaveLength(1);
    inp.props.onInput({ currentTarget: { value: "Renamed" } });
    m.patch();
    expect(byClass(m.root, "ai-rename-err")).toHaveLength(0);

    // Non-404 Error and non-Error rejections show error in rename field
    apiHook.rename = async () => Promise.reject(new Error("boom"));
    inp.props.onKeyDown({ key: "Enter", isComposing: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    await flush();
    m.patch();
    expect(textOf(byClass(m.root, "ai-rename-err")[0]!)).toContain("cannot rename it: boom");

    apiHook.rename = async () => Promise.reject("plain-fail");
    inp.props.onKeyDown({ key: "Enter", isComposing: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    await flush();
    m.patch();
    expect(textOf(byClass(m.root, "ai-rename-err")[0]!)).toContain("cannot rename it: plain-fail");

    // In-flight rename ignores a second Enter (editBusy guard), then succeeds with undefined sum.title fallback
    let resolveRename!: (v: any) => void;
    apiHook.rename = () => new Promise((r) => (resolveRename = r));
    inp.props.onKeyDown({ key: "Enter", isComposing: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    inp.props.onKeyDown({ key: "Enter", isComposing: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    resolveRename({});
    await flush();
    m.patch();
    expect(byClass(m.root, "ai-rename")).toHaveLength(0);
    expect(textOf(side)).toContain("Renamed");

    // Row action buttons (Rename & Delete): onMouseDown preventDefault + onClick
    const rowBtns = byClass(m.root, "ai-row-act")[0]!.kids.filter((k) => k.tag === "button");
    const pdBtn = vi.fn();
    rowBtns[0]!.props.onMouseDown({ preventDefault: pdBtn });
    expect(pdBtn).toHaveBeenCalled();
    rowBtns[0]!.props.onClick({ stopPropagation: vi.fn() });
    await flush();
    m.patch();
    // Escape cancels rename and returns focus via backSide
    inp = byClass(m.root, "ai-rename")[0]!;
    inp.props.onKeyDown({ key: "Escape", isComposing: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    await flush();
    m.patch();
    expect(byClass(m.root, "ai-rename")).toHaveLength(0);

    // Rename returning 404 on a non-current conv (c2) removes it without clearing current conv
    m.key("j", { target: side });
    m.key("r", { target: side });
    await flush();
    m.patch();
    inp = byClass(m.root, "ai-rename")[0]!;
    inp.props.onInput({ currentTarget: { value: "Second" } });
    apiHook.rename = async () => Promise.reject(new ApiError(404, "not_found", "gone"));
    inp.props.onKeyDown({ key: "Enter", isComposing: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    await flush();
    m.patch();
    expect(m.st.store.newConversation).not.toHaveBeenCalled();
    expect(textOf(m.root)).toContain("that conversation is gone");

    // Rename returning 404 on the current conv (c1) calls st.newConversation()
    m.key("k", { target: side });
    m.key("r", { target: side });
    await flush();
    m.patch();
    inp = byClass(m.root, "ai-rename")[0]!;
    inp.props.onInput({ currentTarget: { value: "GoneCur" } });
    apiHook.rename = async () => Promise.reject(new ApiError(404, "not_found", "gone"));
    inp.props.onKeyDown({ key: "Enter", isComposing: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    await flush();
    m.patch();
    expect(m.st.store.newConversation).toHaveBeenCalledTimes(1);

    // Context menu on "New conversation" row runs newFromSide (keep list narrowed to c3)
    apiHook.list = async () => ({ conversations: [convs[2]!] });
    const newRow = byClass(m.root, "ai-side-new")[0]!;
    newRow.props.onContextMenu({ preventDefault: vi.fn(), clientX: 10, clientY: 20 });
    expect(menuHook.last?.title).toBe("Conversations");
    menuHook.last!.items[0]!.run();
    await flush();
    m.patch();
    expect(m.st.store.newConversation).toHaveBeenCalledTimes(2);

    // Context menu on remaining sidebar row (c3): Open, Rename, Delete
    const c3Row = byClass(m.root, "ai-side-row")[1]!;
    c3Row.props.onContextMenu({ preventDefault: vi.fn(), clientX: 15, clientY: 25 });
    expect(menuHook.last?.title).toBe("Third");
    menuHook.last!.items[0]!.run(); // Open
    await flush();
    expect(m.st.store.open).toHaveBeenCalledWith("c3");
    menuHook.last!.items[1]!.run(); // Rename
    await flush();
    m.patch();
    expect(byClass(m.root, "ai-rename")).toHaveLength(1);
    byClass(m.root, "ai-rename")[0]!.props.onKeyDown({ key: "Escape", isComposing: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    await flush();
    m.patch();
    menuHook.last!.items[2]!.run(); // Delete -> opens ConfirmDialog
    m.patch();
    // Cancel in full-screen (histOpen false) focuses sidebar
    const cancelBtn = walk(m.root).find((n) => n.tag === "button" && textOf(n).includes("Cancel"))!;
    cancelBtn.props.onClick();
    await flush();
    m.patch();
    expect(textOf(m.root)).not.toContain("Delete Third?");

    // Delete via sidebar row action button & via d key with 404 from API (treated as deleted)
    const delRowBtn = byClass(m.root, "ai-row-act")[0]!.kids.filter((k) => k.tag === "button")[1]!;
    const pdDel = vi.fn();
    delRowBtn.props.onMouseDown({ preventDefault: pdDel });
    expect(pdDel).toHaveBeenCalled();
    delRowBtn.props.onClick({ stopPropagation: vi.fn() });
    m.patch();
    expect(textOf(m.root)).toContain("Delete Third?");
    apiHook.del = async () => Promise.reject(new ApiError(404, "not_found", "already gone"));
    apiHook.list = async () => ({ conversations: [] });
    const form = walk(m.root).find((n) => n.tag === "form" && textOf(n).includes("This cannot be undone"))!;
    // Calling onSubmit twice exercises both the delete and the `!c` guard
    form.props.onSubmit({ preventDefault() {} });
    form.props.onSubmit({ preventDefault() {} });
    await flush();
    m.patch();
    expect(byClass(m.root, "ai-side-row")).toHaveLength(1);

    // Sidebar d key on a row
    apiHook.list = async () => ({ conversations: [{ id: "c4", title: "", updated: new Date().toISOString(), model: "openai/gpt-4" }] });
    const m2 = mountConv({ mode: "full" });
    m2.focusInside();
    await flush();
    m2.patch();
    const side2 = byClass(m2.root, "ai-side")[0]!;
    side2.props["on:focusin"]?.();
    m2.key("j", { target: side2 });
    // Context menu on untitled conversation uses "(untitled)"
    byClass(m2.root, "ai-side-row")[1]!.props.onContextMenu({ preventDefault: vi.fn(), clientX: 5, clientY: 5 });
    expect(menuHook.last?.title).toBe("(untitled)");
    m2.key("d", { target: side2 });
    m2.patch();
    expect(textOf(m2.root)).toContain("Delete (untitled)?");
    m2.dispose();
    m.dispose();
  });

  it("supports rename, context menu, and delete cancel in /history and drawer mode", async () => {
    const convs: ConversationSummary[] = [
      { id: "h1", title: "HistOne", updated: new Date().toISOString(), model: "openai/gpt-4" },
    ];
    apiHook.list = async () => ({ conversations: convs });
    const m = mountConv({ mode: "panel" });
    m.focusInside();
    const run = async (cmd: string) => {
      m.type(cmd);
      m.key("Enter", { target: m.textarea() });
      await flush();
      m.patch();
    };

    // /history with one row: r starts rename, sum.title returned, context menu opens
    await run("/history");
    // The list says how many conversations are kept, and for how long.
    expect(textOf(byClass(m.root, "ai-keep")[0]!)).toMatch(/10 most recent .* 7 days/);
    m.key("r");
    await flush();
    m.patch();
    const inp = byClass(m.root, "ai-rename")[0]!;
    inp.props.onInput({ currentTarget: { value: "HistRenamed" } });
    apiHook.rename = async (_id, title) => {
      convs[0] = { ...convs[0]!, title };
      return convs[0]!;
    };
    inp.props.onKeyDown({ key: "Enter", isComposing: false, preventDefault: vi.fn(), stopPropagation: vi.fn() });
    await flush();
    m.patch();
    expect(textOf(m.root)).toContain("HistRenamed");

    // Context menu on history row runs Open
    byClass(m.root, "ai-hist-item")[0]!.props.onContextMenu({ preventDefault: vi.fn(), clientX: 1, clientY: 2 });
    expect(menuHook.last?.title).toBe("HistRenamed");
    menuHook.last!.items[0]!.run();
    await flush();
    expect(m.st.store.open).toHaveBeenCalledWith("h1");

    // Reopen /history, open delete confirm, cancel while histOpen() is true
    await run("/history");
    m.key("d");
    m.patch();
    walk(m.root).find((n) => n.tag === "button" && textOf(n).includes("Cancel"))!.props.onClick();
    m.patch();
    expect(textOf(m.root)).toContain("HistRenamed");

    // Close /history while delete confirm is triggered via menu, then cancel in drawer mode (!histOpen && !full -> focusInput)
    byClass(m.root, "ai-hist-item")[0]!.props.onContextMenu({ preventDefault: vi.fn(), clientX: 1, clientY: 2 });
    m.key("Escape"); // closes history
    menuHook.last!.items[2]!.run(); // opens delete dialog with histOpen() === false in drawer mode
    m.patch();
    walk(m.root).find((n) => n.tag === "button" && textOf(n).includes("Cancel"))!.props.onClick();
    await flush();
    m.patch();
    // Delete in drawer mode with histOpen() === false hits focusInput() on line 688
    menuHook.last!.items[2]!.run();
    m.patch();
    apiHook.del = async () => ({});
    confirmDelete(m.root);
    await flush();
    m.patch();

    // Empty /history: pressing r hits startRename(undefined, backHist)
    apiHook.list = async () => ({ conversations: [] });
    await run("/history");
    m.key("r");
    await flush();
    m.patch();
    expect(byClass(m.root, "ai-rename")).toHaveLength(0);
    m.dispose();
  });

  it("handles header action buttons, history number shortcut, stop button, retry buttons, and Open Admin -> AI banner link", async () => {
    const convs: ConversationSummary[] = [
      { id: "c1", title: "First conv", updated: new Date().toISOString(), model: "openai/gpt-4" },
    ];
    apiHook.list = async () => ({ conversations: convs });

    // 1) Header buttons (+ New, History, Full screen, Close) + history digit shortcut "1" + Stop button
    const m = mountConv({
      mode: "panel",
      state: {
        conv: "c0",
        running: true,
        items: [{ kind: "user", text: "check @pod/web-1" }],
      },
    });
    m.focusInside();
    const stopBtn = byClass(m.root, "ai-stop-btn")[0]!;
    const stopMd = vi.fn();
    stopBtn.props.onMouseDown({ preventDefault: stopMd });
    expect(stopMd).toHaveBeenCalledTimes(1);
    stopBtn.props.onClick();
    expect(m.st.store.stop).toHaveBeenCalledTimes(1);

    const hdrBtns = byClass(m.root, "ai-hdr-btn");
    expect(hdrBtns).toHaveLength(4);
    for (const b of hdrBtns) {
      const md = vi.fn();
      b.props.onMouseDown({ preventDefault: md });
      expect(md).toHaveBeenCalledTimes(1);
    }
    // History button opens /history, then digit "1" opens first conversation
    hdrBtns[1]!.props.onClick();
    await flush();
    m.patch();
    expect(textOf(m.root)).toContain("First conv");
    m.key("1");
    await flush();
    expect(m.st.store.open).toHaveBeenCalledWith("c1");

    // + New button is disabled and blocked while running; once idle it starts a new conversation and clears draft
    m.type("unsent draft");
    expect(hdrBtns[0]!.props.disabled).toBe(true);
    hdrBtns[0]!.props.onClick();
    expect(m.st.store.newConversation).not.toHaveBeenCalled();
    m.st.setState((s) => ({ ...s, running: false }));
    expect(hdrBtns[0]!.props.disabled).toBe(false);
    hdrBtns[0]!.props.onClick();
    expect(m.st.store.newConversation).toHaveBeenCalledTimes(1);
    expect((m.textarea() as any).value).toBe("");

    // Full screen toggle and Close header buttons (Close title does not advertise ctrl-q)
    hdrBtns[2]!.props.onClick();
    expect(m.callbacks.onToggleSize).toHaveBeenCalledTimes(1);
    expect(hdrBtns[3]!.props.title).toBe("Close assistant (a, or ctrl-c when idle)");
    hdrBtns[3]!.props.onClick();
    expect(m.callbacks.onClose).toHaveBeenCalledTimes(1);
    m.dispose();

    // 2) Retry button on note (with trailing summary so lastIndex points to note), both with registry and null registry
    const mRetry = mountConv({
      state: {
        running: false,
        items: [
          { kind: "user", text: "check @pod/web-1" },
          { kind: "text", text: "partial" },
          { kind: "note", text: "the model provider returned an error" },
          { kind: "summary", text: "Failed after 2s", tone: "fail" },
        ],
      },
    });
    const retryBtn = byClass(mRetry.root, "ai-retry-turn")[0]!;
    const retryMd1 = vi.fn();
    retryBtn.props.onMouseDown({ preventDefault: retryMd1 });
    expect(retryMd1).toHaveBeenCalledTimes(1);
    retryBtn.props.onClick();
    expect(mRetry.st.store.ask).toHaveBeenCalledWith(
      "check @pod/web-1",
      { gvr: "v1/pods", namespace: "shop", name: "web-1", view: "describe" },
      [expect.objectContaining({ gvr: "v1/pods", namespace: "shop", name: "web-1" })],
    );
    mRetry.dispose();

    const mNote = mountConv({
      reg: null,
      context: null,
      state: {
        running: false,
        items: [
          { kind: "user", text: "retry from note" },
          { kind: "user", text: "   " },
          { kind: "note", text: "interrupted" },
        ],
      },
    });
    const retryNoteBtn = byClass(mNote.root, "ai-retry-turn")[0]!;
    const retryMd2 = vi.fn();
    retryNoteBtn.props.onMouseDown({ preventDefault: retryMd2 });
    expect(retryMd2).toHaveBeenCalledTimes(1);
    retryNoteBtn.props.onClick();
    expect(mNote.st.store.ask).toHaveBeenCalledWith("retry from note", undefined, []);
    mNote.dispose();

    // 3) NO_PROVIDER banner with onAdminAI link
    const onAdminAI = vi.fn();
    const mNoProv = mountConv({
      info: { ...INFO, models: [] },
      onAdminAI,
    });
    const jumpBtn = byClass(mNoProv.root, "banner-jump")[0]!;
    jumpBtn.props.onClick();
    expect(onAdminAI).toHaveBeenCalledTimes(1);
    mNoProv.dispose();
  });

  it("preserves browser copy on Ctrl+C with selected transcript text, adds Send/Stop button, and handles history loading, >9 hotkeys, and dismissible ns/goal chips", async () => {
    // A-24: Ctrl+C with non-collapsed window selection leaves panel open, does not stop, does not clear draft
    const m = mountConv({
      mode: "panel",
      state: {
        conv: "c1",
        running: false,
        ns: "shop",
        goal: "check crashloops",
        items: [{ kind: "text", text: "kubectl get pods -n shop" }],
      },
    });
    m.focusInside();
    const origGetSel = window.getSelection;
    (window as any).getSelection = () => ({ isCollapsed: false, toString: () => "kubectl get pods" });
    const evIdle = m.key("c", { ctrlKey: true });
    expect(evIdle.preventDefault).not.toHaveBeenCalled();
    expect(m.callbacks.onClose).not.toHaveBeenCalled();
    // While running, Ctrl+C with selection does not stop
    m.st.setState((s) => ({ ...s, running: true }));
    const evRun = m.key("c", { ctrlKey: true });
    expect(evRun.preventDefault).not.toHaveBeenCalled();
    expect(m.st.store.stop).not.toHaveBeenCalled();
    // While typing with draft, Ctrl+C with selection does not clear draft
    m.st.setState((s) => ({ ...s, running: false }));
    m.type("keep my draft");
    const evDraft = m.key("c", { ctrlKey: true, target: m.textarea()! });
    expect(evDraft.preventDefault).not.toHaveBeenCalled();
    expect((m.textarea() as any).value).toBe("keep my draft");
    (window as any).getSelection = origGetSel;

    // A-25: Send button disabled when empty, sends draft on click, swaps to Stop while running
    m.type("   ");
    let sendBtn = byClass(m.root, "ai-send-btn")[0]!;
    expect(textOf(sendBtn)).toContain("Send");
    expect(sendBtn.props.disabled).toBe(true);
    m.type("why is web crashing?");
    sendBtn = byClass(m.root, "ai-send-btn")[0]!;
    expect(sendBtn.props.disabled).toBe(false);
    sendBtn.props.onClick();
    expect(m.st.store.ask).toHaveBeenCalledWith("why is web crashing?", expect.any(Object), []);
    m.st.setState((s) => ({ ...s, running: true }));
    const stopInRow = byClass(m.root, "ai-send-btn")[0]!;
    expect(textOf(stopInRow)).toContain("Stop");
    stopInRow.props.onClick();
    expect(m.st.store.stop).toHaveBeenCalledTimes(1);
    m.st.setState((s) => ({ ...s, running: false }));

    // A-26: Dismissible ns chip and goal bar with ×
    const nsBtn = byClass(m.root, "ai-ns")[0]!;
    expect(nsBtn.tag).toBe("button");
    expect(textOf(nsBtn)).toContain("ns: shop");
    expect(textOf(nsBtn)).toContain("×");
    nsBtn.props.onClick();
    expect(m.st.store.scope).toHaveBeenCalledWith({ ns: "" });
    const goalBtn = byClass(m.root, "ai-goal")[0]!;
    expect(textOf(goalBtn)).toContain("×");

    // A-26: History loading indicator (not "no conversations" while inflight) + no <10> hotkey badges
    let resolveHist!: (v: { conversations: ConversationSummary[] }) => void;
    apiHook.list = () => new Promise((r) => (resolveHist = r));
    const histBtn = byClass(m.root, "ai-hdr-btn")[1]!;
    histBtn.props.onClick();
    expect(textOf(m.root)).toContain("Loading conversations…");
    expect(textOf(m.root)).not.toContain("no conversations");
    const eleven = Array.from({ length: 11 }, (_, i) => ({
      id: `conv-${i + 1}`,
      title: `Conv ${i + 1}`,
      updated: new Date(Date.now() - i * 1000).toISOString(),
      model: "openai/gpt-4",
    }));
    resolveHist({ conversations: eleven });
    await flush();
    const nums = byClass(m.root, "mk-num").map((n) => textOf(n));
    expect(nums.slice(0, 9)).toEqual(["<1>", "<2>", "<3>", "<4>", "<5>", "<6>", "<7>", "<8>", "<9>"]);
    expect(nums[9]).toBe("");
    expect(nums[10]).toBe("");
    m.dispose();
  });
});

describe("Conversation: the remaining buttons", () => {
  const byClass = (root: Node, cls: string) => walk(root).filter((n) => hasClass(n, cls));
  /** A mouse press: it must not take the focus from the input, then the click acts. */
  const click = (n: Node) => {
    const preventDefault = vi.fn();
    (n.props.onMouseDown as ((e: unknown) => void) | undefined)?.({ preventDefault });
    if (n.props.onMouseDown) expect(preventDefault).toHaveBeenCalled();
    (n.props.onClick as () => void)();
  };
  beforeEach(() => {
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ conversations: [] }), { status: 200 }));
  });
  afterEach(() => {
    apiHook.list = null;
    vi.unstubAllGlobals();
  });

  it("sends from the Send button, stops from the Stop button and removes the namespace scope", () => {
    const m = mountConv({ state: { ns: "shop" } });
    m.type("why is web-1 failing?");
    click(byClass(m.root, "ai-send-btn")[0]!);
    expect(m.st.store.ask).toHaveBeenCalled();
    click(byClass(m.root, "ai-ns")[0]!);
    expect(m.st.store.scope).toHaveBeenCalledWith({ ns: "" });
    m.st.setState((s) => ({ ...s, running: true }));
    m.patch();
    click(byClass(m.root, "ai-send-btn")[0]!);
    expect(m.st.store.stop).toHaveBeenCalledTimes(1);
    m.dispose();
  });

  it("reads the list beside the conversation again after a failure, and asks to stop a response before a new one", async () => {
    let fail = true;
    let reads = 0;
    apiHook.list = async () => {
      reads++;
      if (fail) throw new Error("list is down");
      return { conversations: [] };
    };
    const m = mountConv({ mode: "full" });
    await vi.waitFor(() => expect(textOf(m.root)).toContain("list is down"));
    fail = false;
    const before = reads;
    click(byClass(byClass(m.root, "ai-side")[0]!, "ai-retry")[0]!);
    await vi.waitFor(() => expect(textOf(m.root)).not.toContain("list is down"));
    expect(reads).toBeGreaterThan(before);

    m.st.setState((s) => ({ ...s, running: true }));
    m.patch();
    const fresh = byClass(m.root, "ai-side-new")[0]!;
    (fresh.props.onMouseDown as (e: unknown) => void)({ preventDefault() {} });
    (fresh.props.onClick as (() => void) | undefined)?.();
    m.patch();
    expect(m.st.store.newConversation).not.toHaveBeenCalled();
    expect(textOf(m.root)).toContain("stop the current response first");
    m.dispose();
  });

  it("drops the answer of a history read that a newer one replaced", async () => {
    const waiting: ((v: { conversations: ConversationSummary[] }) => void)[] = [];
    apiHook.list = () => new Promise((r) => waiting.push(r));
    const m = mountConv({});
    const open = () => click(findAll(m.root, "button").find((b) => String(b.props.title).startsWith("Conversation history"))!);
    open();
    open();
    expect(waiting.length).toBeGreaterThanOrEqual(2);
    const row = (title: string) => ({ conversations: [{ id: title, title, updated: new Date().toISOString(), model: "openai/gpt-4" }] });
    waiting[waiting.length - 1]!(row("newer answer"));
    waiting[waiting.length - 2]!(row("older answer"));
    for (let i = 0; i < 10; i++) await Promise.resolve();
    m.patch();
    expect(textOf(m.root)).toContain("newer answer");
    expect(textOf(m.root)).not.toContain("older answer");
    m.dispose();
  });
});

describe("Conversation: long model lists and odd failures", () => {
  beforeEach(() => {
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ conversations: [] }), { status: 200 }));
  });
  afterEach(() => {
    apiHook.list = null;
    vi.unstubAllGlobals();
  });

  it("numbers the first nine models only", () => {
    const models = Array.from({ length: 10 }, (_, i): ModelInfo => ({ ref: `p/m${i}`, label: `M${i}`, provider: "P", redact: true, key: "shared" }));
    const m = mountConv({ info: { ...INFO, models } });
    m.type("/model");
    m.focusInside();
    m.key("Enter", { target: m.textarea() });
    const nums = walk(m.root).filter((n) => hasClass(n, "mk-num"));
    expect(nums.map((n) => textOf(n))).toEqual([...Array.from({ length: 9 }, (_, i) => `<${i + 1}>`), ""]);
    expect(nums.map((n) => n.props["aria-hidden"])).toEqual([...Array(9).fill(undefined), "true"]);
    m.dispose();
  });

  it("shows a thrown value that is not an Error when the conversations cannot be read", async () => {
    apiHook.list = () => Promise.reject("proxy said no");
    const m = mountConv({ mode: "full" });
    await vi.waitFor(() => expect(textOf(m.root)).toContain("cannot load conversations: proxy said no"));
    m.dispose();
  });
});

describe("Conversation: files", () => {
  beforeEach(() => {
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ conversations: [] }), { status: 200 }));
  });
  afterEach(() => vi.unstubAllGlobals());

  const dt = (files: File[], text = "") => ({ types: ["Files"], files, getData: () => text });
  const dropOn = (m: ReturnType<typeof mountConv>, files: File[]) => {
    const e = { dataTransfer: dt(files), preventDefault: vi.fn() };
    m.aiRoot().props.onDrop(e);
    return e;
  };
  const f = (name: string, text = "hello") => new File([text], name);
  const chips = (m: ReturnType<typeof mountConv>) => walk(m.root).filter((n) => hasClass(n, "ai-file-chip"));

  it("holds dropped files, refuses keys, and sends them with the question", async () => {
    const m = mountConv({ context: null });
    m.focusInside();
    const over = { dataTransfer: dt([]), preventDefault: vi.fn() };
    m.aiRoot().props.onDragOver(over);
    expect(over.preventDefault).toHaveBeenCalled();
    expect(textOf(m.root)).toContain("Drop text files");
    m.aiRoot().props.onDragLeave({ relatedTarget: null });
    expect(textOf(m.root)).not.toContain("Drop text files");
    // something that is not a file is left to the browser
    const text = { dataTransfer: { types: ["text/plain"] }, preventDefault: vi.fn() };
    m.aiRoot().props.onDragOver(text);
    m.aiRoot().props.onDrop(text);
    expect(text.preventDefault).not.toHaveBeenCalled();

    dropOn(m, [f("id_rsa"), f("a.log")]);
    await vi.waitFor(() => expect(chips(m).length).toBe(1));
    await vi.waitFor(() => expect(textOf(m.root)).toContain("id_rsa looks like a key"));
    expect(textOf(m.root)).toContain("Goes to OpenAI");
    // the same name again replaces it; a fourth file is refused
    dropOn(m, [f("a.log", "new"), f("b.log"), f("c.log"), f("d.log")]);
    await vi.waitFor(() => expect(textOf(m.root)).toContain("3 files at most"));
    expect(chips(m).length).toBe(3);
    chips(m)[2]!.props.onMouseDown({ preventDefault: vi.fn() });
    chips(m)[2]!.props.onClick();
    expect(chips(m).length).toBe(2);

    // a file needs a question
    m.key("Enter", { target: m.textarea() });
    expect(textOf(m.root)).toContain("type what you want to know about the file");
    m.type("what is it");
    m.key("Enter", { target: m.textarea() });
    expect(m.st.store.ask).toHaveBeenCalledWith("what is it", undefined, [], [
      { name: "a.log", text: "new" },
      { name: "b.log", text: "hello" },
    ]);
    expect(chips(m).length).toBe(0);
    m.dispose();
  });

  it("goes with a typed answer, waits for a proposal, and is dropped with a new conversation", async () => {
    const m = mountConv({ context: null, state: { conv: "c", waiting: "question", items: [{ kind: "question", question: { id: "q1", text: "Which?", options: ["A"] } }] } });
    m.focusInside();
    dropOn(m, [f("a.log")]);
    await vi.waitFor(() => expect(chips(m).length).toBe(1));
    m.type("this one");
    m.key("Enter", { target: m.textarea() });
    expect(m.st.store.answer).toHaveBeenCalledWith("this one", undefined, [{ name: "a.log", text: "hello" }]);

    m.st.setState((s) => ({ ...s, waiting: "proposal", items: [{ kind: "proposal", proposal: CARD }, { kind: "user", text: "x", files: [{ name: "old.log", bytes: 5, hidden: 2 }] }] }));
    expect(textOf(m.root)).toContain("old.log (5 B, 2 hidden)");
    dropOn(m, [f("a.log")]);
    await vi.waitFor(() => expect(chips(m).length).toBe(1));
    m.type("no");
    m.key("Enter", { target: m.textarea() });
    expect(textOf(m.root)).toContain("decide on the proposal first");
    expect(m.st.store.reject).not.toHaveBeenCalled();
    m.st.setState((s) => ({ ...s, waiting: "" }));
    m.type("/new");
    m.key("Enter", { target: m.textarea() });
    expect(chips(m).length).toBe(0);
    m.dispose();
  });

  it("takes pasted and picked files, not pasted text; says when a line is too long", async () => {
    const m = mountConv({ context: null });
    m.focusInside();
    const paste = (text: string) => {
      const e = { clipboardData: dt([f("p.log")], text), preventDefault: vi.fn() };
      m.textarea()!.props.onPaste(e);
      return e;
    };
    expect(paste("words").preventDefault).not.toHaveBeenCalled();
    expect(paste("").preventDefault).toHaveBeenCalled();
    await vi.waitFor(() => expect(chips(m).length).toBe(1));

    let picker: any;
    const make = document.createElement;
    document.createElement = ((t: string) => (picker = (make as any)(t))) as any;
    m.type("/file");
    m.key("Enter", { target: m.textarea() });
    expect(picker.click).toHaveBeenCalled();
    picker.onchange(); // cancelled
    picker.files = [f("long.txt", "x".repeat(99_999))];
    picker.onchange();
    await vi.waitFor(() => expect(chips(m).length).toBe(2));
    m.type("read it");
    m.key("Enter", { target: m.textarea() });
    expect(textOf(m.root)).toContain("lines too long");
    expect(m.st.store.ask).not.toHaveBeenCalled();
    m.dispose();
  });

  it("does not take files while the assistant is not available", () => {
    const m = mountConv({ info: null });
    m.aiRoot().props.onDragOver({ dataTransfer: dt([]), preventDefault: vi.fn() });
    expect(textOf(m.root)).not.toContain("Drop text files");
    expect(dropOn(m, [f("a.log")]).preventDefault).toHaveBeenCalled(); // the browser would open it
    expect(chips(m).length).toBe(0);
    m.dispose();
  });
});
