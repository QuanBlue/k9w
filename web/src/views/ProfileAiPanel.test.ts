import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import { notifyPrefsApplied, setPrefChangedHandler } from "../prefsBus";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import ProfileAiPanel, { AI_LANGUAGE_KEY, AI_MODEL_KEY, deleteConversationsSequentially, readSavedLanguage, writeSavedLanguage } from "./ProfileAiPanel";

const h = vi.hoisted(() => ({
  getAiInfo: vi.fn(),
  listConversations: vi.fn(),
  deleteConversation: vi.fn(),
  getUserKeys: vi.fn(),
}));

vi.mock("../ai/api", () => ({
  getAiInfo: (...a: unknown[]) => h.getAiInfo(...a),
  listConversations: (...a: unknown[]) => h.listConversations(...a),
  deleteConversation: (...a: unknown[]) => h.deleteConversation(...a),
}));

vi.mock("../ai/adminApi", () => ({
  getUserKeys: (...a: unknown[]) => h.getUserKeys(...a),
}));

vi.mock("../components/Frame", () => ({
  Banner: (p: any) => [createNode("banner", p.level), p.children],
}));

const flush = () => new Promise<void>((r) => setImmediate(r));

function setupStorage() {
  const m = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => m.set(k, v),
    removeItem: (k: string) => m.delete(k),
  });
  return m;
}

beforeEach(() => {
  h.getAiInfo.mockReset();
  h.listConversations.mockReset();
  h.deleteConversation.mockReset();
  h.getUserKeys.mockReset();
  h.getUserKeys.mockResolvedValue([]);
  vi.stubGlobal("document", {
    activeElement: null,
    getElementById: () => null,
    querySelector: () => null,
    querySelectorAll: () => [],
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  });
});

afterEach(() => {
  setPrefChangedHandler(undefined);
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("deleteConversationsSequentially", () => {
  it("deletes one by one and skips conversations that are already gone (404)", async () => {
    const order: string[] = [];
    const res = await deleteConversationsSequentially(["c1", "c2", "c3"], async (id) => {
      order.push(id);
      if (id === "c2") throw new ApiError(404, "not_found", "not found");
    });
    expect(order).toEqual(["c1", "c2", "c3"]);
    expect(res).toEqual({ deleted: 2, skipped: 1, left: 0 });
  });

  it("stops on the first non-404 error and reports how many are left", async () => {
    const order: string[] = [];
    const res = await deleteConversationsSequentially(["c1", "c2", "c3", "c4"], async (id) => {
      order.push(id);
      if (id === "c2") throw new ApiError(503, "unavailable", "store busy");
    });
    expect(order).toEqual(["c1", "c2"]);
    expect(res).toEqual({ deleted: 1, skipped: 0, left: 3, error: "503 store busy" });
  });
});

describe("ProfileAiPanel", () => {
  it("selects default model and answer language, shows personal API keys when allowed, and deletes all saved conversations", async () => {
    const store = setupStorage();
    const changed = vi.fn();
    setPrefChangedHandler(changed);
    const onApiKeys = vi.fn();
    const onFlash = vi.fn();
    const onFocusIndex = vi.fn();
    const onFocusCount = vi.fn();
    const onConversationsDeleted = vi.fn();
    let focusAi: ((i: number) => void) | undefined;
    const [keysVersion, setKeysVersion] = createSignal(0);

    h.getAiInfo.mockResolvedValue({
      models: [
        { ref: "anthropic/claude", label: "Claude", provider: "anthropic", key: "shared" },
        { ref: "openai/gpt", label: "GPT", provider: "openai", unavailable: true },
      ],
      readOnly: true,
      toolCallsPerTurn: 5,
      userKeys: true,
    });
    h.getUserKeys.mockResolvedValue([
      { id: "shared", label: "Shared", type: "openai", allowUserKeys: false, hasOwnKey: false, hasSharedKey: true },
      { id: "anthropic", label: "Anthropic", type: "anthropic", allowUserKeys: true, hasOwnKey: false, hasSharedKey: true },
    ]);
    h.listConversations
      .mockResolvedValueOnce({
        conversations: [
          { id: "c1", title: "First", updatedAt: "2026-03-01T10:00:00Z", model: "anthropic/claude", turns: 2 },
          { id: "c2", title: "Second", updatedAt: "2026-03-01T11:00:00Z", model: "anthropic/claude", turns: 1 },
        ],
      })
      .mockResolvedValueOnce({ conversations: [] });
    h.deleteConversation.mockImplementation(async (id: string) => {
      if (id === "c2") throw new ApiError(404, "not_found", "already gone");
      return {};
    });

    const root = createNode("root");
    let aiForm: { changes: () => readonly any[]; save: (after?: () => void) => boolean; discard: () => boolean } | undefined;
    const dispose = render(
      () =>
        createComponent(ProfileAiPanel as any, {
          onApiKeys,
          onFlash,
          onConversationsDeleted,
          keysVersion,
          onFocusIndex,
          onFocusCount,
          focusRef: (fn: (i: number) => void) => (focusAi = fn),
          formRef: (fh: any) => (aiForm = fh),
        }) as any,
      root,
    );
    await flush();

    expect(textOf(root)).toContain("2 saved conversations.");
    expect(onFocusCount).toHaveBeenLastCalledWith(4);
    expect(aiForm!.changes()).toHaveLength(0);

    // Open model Select and pick Claude (staged until save), then discard, then re-pick and save
    const selBtn = findAll(root, "button").find((b) => b.props.id === "profile-ai-model-select")!;
    selBtn.props.onClick({ detail: 1 });
    const claudeOpt = findAll(root, "li").find((li) => li.props["data-value"] === "anthropic/claude")!;
    claudeOpt.props.onClick({ preventDefault: vi.fn() });
    expect(store.has(AI_MODEL_KEY)).toBe(false);
    expect(aiForm!.changes()).toHaveLength(1);
    expect(aiForm!.discard()).toBe(true);
    expect(aiForm!.changes()).toHaveLength(0);

    selBtn.props.onClick({ detail: 1 });
    findAll(root, "li")
      .find((li) => li.props["data-value"] === "anthropic/claude")!
      .props.onClick({ preventDefault: vi.fn() });
    expect(aiForm!.save()).toBe(true);
    expect(store.get(AI_MODEL_KEY)).toBe("anthropic/claude");
    expect(changed).toHaveBeenCalledTimes(1);

    selBtn.props.onClick({ detail: 1 });
    findAll(root, "li")
      .find((li) => li.props["data-value"] === "")!
      .props.onClick({ preventDefault: vi.fn() });
    expect(aiForm!.save()).toBe(true);
    expect(store.has(AI_MODEL_KEY)).toBe(false);

    // Answer language defaults to auto, saves Vietnamese and English, and clears back to auto.
    const langBtn = findAll(root, "button").find((b) => b.props.id === "profile-ai-language-select")!;
    expect(langBtn.props["data-value"]).toBe("auto");
    langBtn.props.onClick({ detail: 1 });
    findAll(root, "li")
      .find((li) => li.props["data-value"] === "vi")!
      .props.onClick({ preventDefault: vi.fn() });
    expect(store.has(AI_LANGUAGE_KEY)).toBe(false);
    expect(aiForm!.save()).toBe(true);
    expect(store.get(AI_LANGUAGE_KEY)).toBe("vi");
    expect(langBtn.props["data-value"]).toBe("vi");
    expect(changed).toHaveBeenCalledTimes(3);

    langBtn.props.onClick({ detail: 1 });
    findAll(root, "li")
      .find((li) => li.props["data-value"] === "en")!
      .props.onClick({ preventDefault: vi.fn() });
    expect(aiForm!.save()).toBe(true);
    expect(store.get(AI_LANGUAGE_KEY)).toBe("en");
    expect(langBtn.props["data-value"]).toBe("en");

    langBtn.props.onClick({ detail: 1 });
    findAll(root, "li")
      .find((li) => li.props["data-value"] === "auto")!
      .props.onClick({ preventDefault: vi.fn() });
    expect(aiForm!.save()).toBe(true);
    expect(store.has(AI_LANGUAGE_KEY)).toBe(false);
    expect(langBtn.props["data-value"]).toBe("auto");

    // Synced prefs update refreshes both model and language
    store.delete(AI_MODEL_KEY);
    store.set(AI_LANGUAGE_KEY, "vi");
    notifyPrefsApplied();
    expect(selBtn.props["data-value"]).toBe("");
    expect(langBtn.props["data-value"]).toBe("vi");

    // KeysDialog change refreshes model info and key availability
    setKeysVersion(1);
    await flush();
    expect(h.getAiInfo).toHaveBeenCalledTimes(2);
    expect(h.getUserKeys).toHaveBeenCalledTimes(2);

    // Personal API keys block is shown and launches KeysDialog
    expect(textOf(root)).toContain("Personal API keys");
    const keysBtn = findAll(root, "button").find((b) => textOf(b).includes("Manage API keys"))!;
    keysBtn.props.onClick();
    expect(onApiKeys).toHaveBeenCalledTimes(1);

    // Focus cycling targets model (0), language (1), keys (2), and delete button (3)
    const delBtn = findAll(root, "button").find((b) => textOf(b).includes("Delete all my conversations"))!;
    const focusModel = vi.fn();
    const focusLang = vi.fn();
    const focusKeys = vi.fn();
    const focusDel = vi.fn();
    (selBtn as any).focus = focusModel;
    (langBtn as any).focus = focusLang;
    (keysBtn as any).focus = focusKeys;
    (delBtn as any).focus = focusDel;
    focusAi?.(0);
    focusAi?.(1);
    focusAi?.(2);
    focusAi?.(3);
    expect(focusModel).toHaveBeenCalledTimes(1);
    expect(focusLang).toHaveBeenCalledTimes(1);
    expect(focusKeys).toHaveBeenCalledTimes(1);
    expect(focusDel).toHaveBeenCalledTimes(1);

    // Focus cycling is suppressed while a modal is open
    vi.stubGlobal("document", { ...document, querySelector: (sel: string) => (sel === "[data-modal]" ? {} : null) });
    focusAi?.(0);
    expect(focusModel).toHaveBeenCalledTimes(1);
    vi.stubGlobal("document", { ...document, querySelector: () => null });

    // Row onFocusIn reports 0..3 when keys block is shown
    const rowById = (id: string) => findAll(root, "div").find((d) => d.props.id === id)!;
    rowById("profile-ai-model").props.onFocusIn();
    rowById("profile-ai-language").props.onFocusIn();
    rowById("profile-ai-keys").props.onFocusIn();
    rowById("profile-ai-convs").props.onFocusIn();
    expect(onFocusIndex.mock.calls.map((c) => c[0])).toEqual([0, 1, 2, 3]);

    // Click Delete all -> Confirm -> deletes c1, skips 404 c2, refreshes list
    delBtn.props.onClick();
    expect(textOf(root)).toContain("Delete all 2 saved conversations?");
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(h.deleteConversation).toHaveBeenCalledWith("c1");
    expect(h.deleteConversation).toHaveBeenCalledWith("c2");
    expect(onConversationsDeleted).toHaveBeenCalledTimes(1);
    expect(onFlash).toHaveBeenCalledWith("Deleted 1 saved conversation.", "ok");
    expect(textOf(root)).toContain("No saved conversations.");

    dispose();
  });

  it("says which questions administrators can read, and nothing at off", async () => {
    setupStorage();
    h.listConversations.mockResolvedValue({ conversations: [] });
    for (const [questionLog, want] of [
      ["refused", "Administrators can read questions the assistant refused."],
      ["all", "Administrators can read the questions you ask the assistant."],
      ["off", ""],
    ] as const) {
      h.getAiInfo.mockResolvedValue({ models: [], readOnly: false, toolCallsPerTurn: 0, userKeys: false, questionLog });
      const root = createNode("root");
      const dispose = render(() => createComponent(ProfileAiPanel as any, { onApiKeys: vi.fn(), keysVersion: () => 0 }) as any, root);
      await flush();
      await flush();
      if (want) expect(textOf(root)).toContain(want);
      else expect(textOf(root)).not.toContain("Administrators can read");
      dispose();
    }
  });

  it("hides personal API keys when no provider allows them or on fetch error, and keeps 3-item focus indices", async () => {
    setupStorage();
    const onFocusIndex = vi.fn();
    const onFocusCount = vi.fn();
    let focusAi: ((i: number) => void) | undefined;
    const [keysVersion, setKeysVersion] = createSignal(0);

    h.getAiInfo.mockResolvedValue({ models: [], readOnly: true, toolCallsPerTurn: 0, userKeys: false });
    h.listConversations.mockResolvedValue({ conversations: [] });
    h.getUserKeys
      .mockResolvedValueOnce([{ id: "shared", label: "Shared", type: "openai", allowUserKeys: false, hasOwnKey: false, hasSharedKey: true }])
      .mockRejectedValueOnce(new ApiError(501, "ai_unavailable", "no store"));

    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(ProfileAiPanel as any, {
          onApiKeys: vi.fn(),
          keysVersion,
          onFocusIndex,
          onFocusCount,
          focusRef: (fn: (i: number) => void) => (focusAi = fn),
        }) as any,
      root,
    );
    await flush();

    expect(textOf(root)).not.toContain("Personal API keys");
    expect(textOf(root)).not.toContain("Manage API keys");
    expect(onFocusCount).toHaveBeenLastCalledWith(3);

    const selBtn = findAll(root, "button").find((b) => b.props.id === "profile-ai-model-select")!;
    const langBtn = findAll(root, "button").find((b) => b.props.id === "profile-ai-language-select")!;
    const delBtn = findAll(root, "button").find((b) => textOf(b).includes("Delete all my conversations"))!;
    const focusModel = vi.fn();
    const focusLang = vi.fn();
    const focusDel = vi.fn();
    (selBtn as any).focus = focusModel;
    (langBtn as any).focus = focusLang;
    (delBtn as any).focus = focusDel;
    focusAi?.(0);
    focusAi?.(1);
    focusAi?.(2);
    expect(focusModel).toHaveBeenCalledTimes(1);
    expect(focusLang).toHaveBeenCalledTimes(1);
    expect(focusDel).toHaveBeenCalledTimes(1);

    const rowById = (id: string) => findAll(root, "div").find((d) => d.props.id === id)!;
    rowById("profile-ai-convs").props.onFocusIn();
    expect(onFocusIndex).toHaveBeenLastCalledWith(2);

    // Fetch error keeps block hidden without showing an error banner
    setKeysVersion(1);
    await flush();
    expect(textOf(root)).not.toContain("Personal API keys");
    expect(textOf(root)).not.toContain("no store");

    dispose();
  });

  it("handles storage errors, unknown language values, and info/conversations errors gracefully", async () => {
    vi.stubGlobal("localStorage", {
      getItem: () => {
        throw new Error("blocked");
      },
      setItem: () => {
        throw new Error("blocked");
      },
      removeItem: () => {
        throw new Error("blocked");
      },
    });
    expect(readSavedLanguage()).toBe("auto");
    expect(writeSavedLanguage("vi")).toBe("vi");
    expect(writeSavedLanguage("bogus")).toBe("auto");

    // Rendering with throwing localStorage exercises readSavedModel/writeSavedModel catch paths
    h.getAiInfo.mockResolvedValueOnce({ models: [{ ref: "a/m", label: "M", provider: "a" }], readOnly: true, toolCallsPerTurn: 1, userKeys: false });
    h.listConversations.mockResolvedValueOnce({ conversations: [] });
    h.getUserKeys.mockResolvedValueOnce([]);
    const throwRoot = createNode("root");
    let throwForm: { save: () => boolean } | undefined;
    const disposeThrow = render(() => createComponent(ProfileAiPanel as any, { onApiKeys: vi.fn(), formRef: (fh: any) => (throwForm = fh) }) as any, throwRoot);
    await flush();
    const throwSel = findAll(throwRoot, "button").find((b) => b.props.id === "profile-ai-model-select")!;
    throwSel.props.onClick({ detail: 1 });
    findAll(throwRoot, "li")
      .find((li) => li.props["data-value"] === "a/m")!
      .props.onClick({ preventDefault: vi.fn() });
    throwForm!.save();
    disposeThrow();

    const store = setupStorage();
    store.set(AI_LANGUAGE_KEY, "klingon");
    expect(readSavedLanguage()).toBe("auto");
    store.set(AI_MODEL_KEY, "custom/missing-model");

    h.getAiInfo.mockRejectedValueOnce(new ApiError(500, "err", "models down"));
    h.listConversations.mockRejectedValueOnce(new ApiError(500, "err", "convs down"));
    h.getUserKeys.mockResolvedValueOnce([]);

    const root = createNode("root");
    const dispose = render(() => createComponent(ProfileAiPanel as any, { onApiKeys: vi.fn() }) as any, root);
    await flush();

    expect(textOf(root)).toContain("Cannot load available models: 500 models down");
    expect(textOf(root)).toContain("Cannot load saved conversations: 500 convs down");
    expect(textOf(root)).toContain("custom/missing-model (not currently listed)");

    dispose();

    // Disposing while async loads or bulk delete are in flight exits cleanly without updating state
    let resolveInfo!: (v: unknown) => void;
    let resolveKeys!: (v: unknown) => void;
    let resolveConvs!: (v: unknown) => void;
    h.getAiInfo.mockReturnValueOnce(new Promise((r) => (resolveInfo = r)));
    h.getUserKeys.mockReturnValueOnce(new Promise((r) => (resolveKeys = r)));
    h.listConversations.mockReturnValueOnce(new Promise((r) => (resolveConvs = r)));
    const pendingRoot = createNode("root");
    const disposePending = render(() => createComponent(ProfileAiPanel as any, { onApiKeys: vi.fn() }) as any, pendingRoot);
    disposePending();
    resolveInfo({ models: [], readOnly: true, toolCallsPerTurn: 0, userKeys: false });
    resolveKeys([{ id: "p", label: "P", type: "openai", allowUserKeys: true, hasOwnKey: false, hasSharedKey: false }]);
    resolveConvs({ conversations: [] });
    await flush();

    // Unmount during in-flight bulk delete + double-submit guard
    let resolveDel!: () => void;
    h.getAiInfo.mockResolvedValueOnce({ models: [], readOnly: true, toolCallsPerTurn: 0, userKeys: false });
    h.getUserKeys.mockResolvedValueOnce([]);
    h.listConversations.mockResolvedValueOnce({
      conversations: [{ id: "c1", title: "One", updatedAt: "2026-03-01T10:00:00Z", model: "m", turns: 1 }],
    });
    h.deleteConversation.mockReturnValueOnce(new Promise<void>((r) => (resolveDel = r)));
    const delRoot = createNode("root");
    const disposeDel = render(() => createComponent(ProfileAiPanel as any, { onApiKeys: vi.fn() }) as any, delRoot);
    await flush();
    findAll(delRoot, "button")
      .find((b) => textOf(b).includes("Delete all my conversations"))!
      .props.onClick();
    const form = findAll(delRoot, "form")[0]!;
    const p1 = form.props.onSubmit({ preventDefault: vi.fn() });
    // Second submit while deleting is ignored
    const p2 = form.props.onSubmit({ preventDefault: vi.fn() });
    disposeDel();
    resolveDel();
    await Promise.all([p1, p2]);
    await flush();
  });

  it("reports partial failure with remaining count when bulk delete stops on an error", async () => {
    setupStorage();
    h.getAiInfo.mockResolvedValue({ models: [], readOnly: true, toolCallsPerTurn: 0, userKeys: false });
    h.listConversations
      .mockResolvedValueOnce({
        conversations: [
          { id: "c1", title: "One", updatedAt: "2026-03-01T10:00:00Z", model: "m", turns: 1 },
          { id: "c2", title: "Two", updatedAt: "2026-03-01T10:01:00Z", model: "m", turns: 1 },
          { id: "c3", title: "Three", updatedAt: "2026-03-01T10:02:00Z", model: "m", turns: 1 },
        ],
      })
      .mockResolvedValueOnce({
        conversations: [
          { id: "c2", title: "Two", updatedAt: "2026-03-01T10:01:00Z", model: "m", turns: 1 },
          { id: "c3", title: "Three", updatedAt: "2026-03-01T10:02:00Z", model: "m", turns: 1 },
        ],
      });
    h.deleteConversation.mockImplementation(async (id: string) => {
      if (id === "c2") throw new ApiError(500, "internal", "disk full");
      return {};
    });

    const root = createNode("root");
    const dispose = render(() => createComponent(ProfileAiPanel as any, { onApiKeys: vi.fn() }) as any, root);
    await flush();

    findAll(root, "button")
      .find((b) => textOf(b).includes("Delete all my conversations"))!
      .props.onClick();
    // Cancel once, then reopen and confirm
    findAll(root, "button")
      .find((b) => textOf(b).includes("Cancel"))!
      .props.onClick();
    findAll(root, "button")
      .find((b) => textOf(b).includes("Delete all my conversations"))!
      .props.onClick();
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();

    expect(h.deleteConversation).toHaveBeenCalledTimes(2);
    expect(textOf(root)).toContain("Stopped after error (500 disk full): 2 conversations left.");
    expect(textOf(root)).toContain("Deleted 1 before stopping.");
    expect(textOf(root)).toContain("2 saved conversations.");

    dispose();
  });
});

describe("ProfileAiPanel: edits, jumps, escape and late answers", () => {
  const conv = (id: string) => ({ id, title: id, updatedAt: "2026-03-01T10:00:00Z", model: "m", turns: 1 });
  const info = { models: [{ ref: "a/one", label: "", provider: "a" }], readOnly: true, toolCallsPerTurn: 1, userKeys: false };

  function mount(extra: Record<string, unknown> = {}) {
    let form: any;
    const root = createNode("root");
    const dispose = render(() => createComponent(ProfileAiPanel as any, { onApiKeys: vi.fn(), formRef: (f: any) => (form = f), ...extra }) as any, root);
    const byId = (id: string) => findAll(root, "button").find((b) => b.props.id === id)!;
    const pick = (id: string, value: string) => {
      byId(id).props.onClick({ detail: 1 });
      findAll(root, "li").find((li) => li.props["data-value"] === value)!.props.onClick({ preventDefault: vi.fn() });
    };
    const del = () => findAll(root, "button").find((b) => textOf(b).includes("Delete all my conversations") || textOf(b).includes("Deleting"))!;
    return { root, dispose, byId, pick, del, form: () => form };
  }

  it("warns when there is nothing to save or discard, jumps to a changed field, and runs what comes after a save", async () => {
    setupStorage();
    h.getAiInfo.mockResolvedValue(info);
    h.listConversations.mockResolvedValue({});
    const onFlash = vi.fn();
    const m = mount({ onFlash });
    await flush();
    expect(m.form().save()).toBe(false);
    expect(m.form().discard()).toBe(false);
    expect(onFlash.mock.calls).toEqual([
      ["no changes to save", "warn"],
      ["no edits to discard", "warn"],
    ]);
    m.pick("profile-ai-model-select", "a/one");
    m.pick("profile-ai-language-select", "vi");
    const spies = ["profile-ai-model-select", "profile-ai-language-select"].map((id) => {
      const b = m.byId(id) as any;
      b.scrollIntoView = vi.fn();
      b.focus = vi.fn();
      return b;
    });
    for (const c of m.form().changes()) c.onJump();
    for (const b of spies) {
      expect(b.scrollIntoView).toHaveBeenCalledWith({ block: "center" });
      expect(b.focus).toHaveBeenCalledWith({ preventScroll: true });
    }
    const after = vi.fn();
    expect(m.form().save(after)).toBe(true);
    expect(after).toHaveBeenCalled();

    // Settings synced from elsewhere do not overwrite an unsaved pick.
    m.pick("profile-ai-model-select", "");
    notifyPrefsApplied();
    expect(m.byId("profile-ai-model-select").props["data-value"]).toBe("");
    m.dispose();
  });

  it("leaves a field with Escape for the content area", async () => {
    setupStorage();
    h.getAiInfo.mockResolvedValue(info);
    h.listConversations.mockResolvedValue({ conversations: [] });
    const focus = vi.fn();
    const m = mount();
    await flush();
    vi.stubGlobal("document", { ...document, getElementById: (id: string) => (id === "profile-content" ? { focus } : null) });
    for (const id of ["profile-ai-model-select", "profile-ai-language-select"]) {
      const b = m.byId(id);
      const key = b.props.onKeyDown ?? b.props["on:keydown"];
      const stopPropagation = vi.fn();
      key({ key: "a", stopPropagation, preventDefault: vi.fn() });
      expect(stopPropagation).not.toHaveBeenCalled();
      key({ key: "Escape", stopPropagation, preventDefault: vi.fn() });
      expect(stopPropagation).toHaveBeenCalled();
    }
    expect(focus).toHaveBeenCalledTimes(2);
    m.dispose();
  });

  it.each([
    ["all already gone", new ApiError(404, "not_found", "gone"), "All saved conversations were already gone.", "warn"],
    ["a failure before any was deleted", new ApiError(500, "internal", "disk full"), "Stopped after error (500 disk full): 1 conversation left.", "err"],
  ])("reports %s", async (_name, error, message, level) => {
    setupStorage();
    h.getAiInfo.mockResolvedValue(info);
    h.listConversations.mockResolvedValue({ conversations: [conv("c1")] });
    h.deleteConversation.mockRejectedValue(error);
    for (const toast of [true, false]) {
      const onFlash = vi.fn();
      const m = mount(toast ? { onFlash } : {});
      await flush();
      m.del().props.onClick();
      await findAll(m.root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
      await flush();
      if (toast) expect(onFlash).toHaveBeenLastCalledWith(message, level);
      else expect(textOf(m.root)).toContain(message);
      m.dispose();
    }
  });

  it("drops answers that come after the panel is gone, but still says the conversations went", async () => {
    setupStorage();
    for (const ok of [true, false]) {
      const settle: (() => void)[] = [];
      const later = (value: unknown) => () => new Promise((res, rej) => settle.push(() => (ok ? res(value) : rej(new Error("late")))));
      h.getAiInfo.mockImplementation(later(info));
      h.getUserKeys.mockImplementation(later([{ allowUserKeys: true }]));
      h.listConversations.mockImplementation(later({ conversations: [conv("c1")] }));
      const m = mount();
      m.dispose();
      for (const f of settle) f();
      await flush();
      expect(textOf(m.root)).not.toContain("Personal API keys");
    }

    h.getAiInfo.mockResolvedValue(info);
    h.getUserKeys.mockResolvedValue([]);
    h.listConversations.mockResolvedValue({ conversations: [conv("c1")] });
    let gone!: () => void;
    h.deleteConversation.mockImplementation(() => new Promise<void>((r) => (gone = r)));
    const onFlash = vi.fn();
    const onConversationsDeleted = vi.fn();
    const m = mount({ onFlash, onConversationsDeleted });
    await flush();
    m.del().props.onClick();
    const form = findAll(m.root, "form")[0]!;
    form.props.onSubmit({ preventDefault: vi.fn() });
    // A second confirm while the first runs does nothing.
    form.props.onSubmit({ preventDefault: vi.fn() });
    expect(textOf(m.root)).toContain("<Deleting…>");
    m.dispose();
    gone();
    await flush();
    expect(h.deleteConversation).toHaveBeenCalledTimes(1);
    expect(onConversationsDeleted).toHaveBeenCalled();
    expect(onFlash).not.toHaveBeenCalled();
  });
});

describe("ProfileAiPanel: reports to the page's flash", () => {
  const conv = (id: string) => ({ id, title: id, updatedAt: "2026-03-01T10:00:00Z", model: "m", turns: 1 });
  const info = { models: [{ ref: "a/one", label: "", provider: "a" }], readOnly: true, toolCallsPerTurn: 1, userKeys: false };

  const run = async (ids: string[], fail: string | undefined) => {
    setupStorage();
    h.getAiInfo.mockResolvedValue(info);
    h.listConversations.mockResolvedValue({ conversations: ids.map(conv) });
    h.deleteConversation.mockImplementation(async (id: string) => {
      if (id === fail) throw new ApiError(500, "internal", "disk full");
    });
    const onFlash = vi.fn();
    const root = createNode("root");
    const dispose = render(() => createComponent(ProfileAiPanel as any, { onApiKeys: vi.fn(), onFlash }) as any, root);
    await flush();
    findAll(root, "button").find((b) => textOf(b).includes("Delete all my conversations"))!.props.onClick();
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    dispose();
    return onFlash;
  };

  it("says how many went, also when it stopped on an error", async () => {
    expect((await run(["c1", "c2"], undefined)).mock.calls.at(-1)).toEqual(["Deleted 2 saved conversations.", "ok"]);
    expect((await run(["c1", "c2"], "c2")).mock.calls.at(-1)).toEqual(["Stopped after error (500 disk full): 1 conversation left. Deleted 1 before stopping.", "err"]);
  });

  it("keeps an unsaved language pick when settings arrive from elsewhere", async () => {
    setupStorage();
    h.getAiInfo.mockResolvedValue(info);
    h.listConversations.mockResolvedValue({ conversations: [] });
    const root = createNode("root");
    const dispose = render(() => createComponent(ProfileAiPanel as any, { onApiKeys: vi.fn() }) as any, root);
    await flush();
    const select = () => findAll(root, "button").find((b) => b.props.id === "profile-ai-language-select")!;
    select().props.onClick({ detail: 1 });
    findAll(root, "li").find((li) => li.props["data-value"] === "vi")!.props.onClick({ preventDefault: vi.fn() });
    notifyPrefsApplied();
    expect(select().props["data-value"]).toBe("vi");
    dispose();
  });
});
