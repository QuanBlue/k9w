import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSignal } from "solid-js";
import { createComponent, createElement, createNode, findAll, insert, render, textOf, type Node } from "../test/renderer";
import { DISCOVERY } from "../test/fixtures";
import { Registry } from "../resources";
import { prefillAssistant } from "./prefill";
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

vi.mock("./guard", async (importOriginal) => {
  const mod = await importOriginal<typeof import("./guard")>();
  return {
    ...mod,
    shownTracker: (clock?: () => number) => mod.shownTracker(clock ?? (() => Date.now())),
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
  namespaces?: string[];
  ns?: string;
  listObjects?: (gvr: string, ns: string, on: (f: any) => void) => () => void;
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
        namespaces: () => opts.namespaces ?? ["default", "shop", "kube-system"],
        ns: () => opts.ns ?? "shop",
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
    const convs: ConversationSummary[] = [
      { id: "c1", title: "First", updated: new Date().toISOString(), model: "openai/gpt-4" },
      { id: "c2", title: "Second", updated: new Date().toISOString(), model: "openai/gpt-4" },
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
    await vi.advanceTimersByTimeAsync(0);
    expect(textOf(m.root)).toContain("del err");

    delFail = false;
    m.key("d"); // deletes c1 (current conv -> calls newConversation)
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
    const convs: ConversationSummary[] = [
      { id: "c1", title: "Alpha issue", updated: new Date().toISOString(), model: "openai/gpt-4" },
      { id: "c2", title: "Beta deploy", updated: new Date().toISOString(), model: "openai/gpt-4" },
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
    const convs: ConversationSummary[] = [
      { id: "c1", title: "Alpha pod", updated: new Date().toISOString(), model: "openai/gpt-4" },
      { id: "c2", title: "Alpha node", updated: new Date().toISOString(), model: "openai/gpt-4" },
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
    (m.st.store.open as any).mockRejectedValueOnce(new Error("open failed"));
    m.type("/history");
    m.key("Escape", { target: ta });
    m.key("Enter", { target: ta });
    await vi.waitFor(() => expect(textOf(m.root)).toContain("Alpha node"));
    const histItems = walk(m.root).filter((n) => hasClass(n, "ai-hist-item"));
    histItems[1]!.props.onClick();
    await vi.waitFor(() => expect(textOf(m.root)).toContain("open failed"));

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
    findAll(histClose, "button").forEach((b) => b.props.onClick?.());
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
