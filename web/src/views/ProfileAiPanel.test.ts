import { createSignal } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api";
import { notifyPrefsApplied, setPrefChangedHandler } from "../prefsBus";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import ProfileAiPanel, { AI_MODEL_KEY, deleteConversationsSequentially } from "./ProfileAiPanel";

const h = vi.hoisted(() => ({
  getAiInfo: vi.fn(),
  listConversations: vi.fn(),
  deleteConversation: vi.fn(),
}));

vi.mock("../ai/api", () => ({
  getAiInfo: (...a: unknown[]) => h.getAiInfo(...a),
  listConversations: (...a: unknown[]) => h.listConversations(...a),
  deleteConversation: (...a: unknown[]) => h.deleteConversation(...a),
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
  it("selects default model, omits personal API keys, and deletes all saved conversations with confirmation", async () => {
    const store = setupStorage();
    const changed = vi.fn();
    setPrefChangedHandler(changed);
    const onFlash = vi.fn();
    const onFocusIndex = vi.fn();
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
    const dispose = render(
      () =>
        createComponent(ProfileAiPanel as any, {
          onFlash,
          keysVersion,
          onFocusIndex,
          focusRef: (fn: (i: number) => void) => (focusAi = fn),
        }) as any,
      root,
    );
    await flush();

    expect(textOf(root)).toContain("2 saved conversations.");

    // Open Select and pick Claude
    const selBtn = findAll(root, "button").find((b) => b.props.id === "profile-ai-model-select")!;
    selBtn.props.onClick({ detail: 1 });
    const claudeOpt = findAll(root, "li").find((li) => li.props["data-value"] === "anthropic/claude")!;
    claudeOpt.props.onClick({ preventDefault: vi.fn() });
    expect(store.get(AI_MODEL_KEY)).toBe("anthropic/claude");
    expect(changed).toHaveBeenCalledTimes(1);

    // Synced prefs update refreshes selected model
    store.delete(AI_MODEL_KEY);
    notifyPrefsApplied();
    expect(selBtn.props["data-value"]).toBe("");

    // KeysDialog change refreshes model info
    setKeysVersion(1);
    await flush();
    expect(h.getAiInfo).toHaveBeenCalledTimes(2);

    // Personal API keys block is removed from Profile > AI
    expect(textOf(root)).not.toContain("Personal API keys");
    expect(textOf(root)).not.toContain("Manage API keys");

    // Focus cycling targets model (0) and delete button (1)
    const delBtn = findAll(root, "button").find((b) => textOf(b).includes("Delete all my conversations"))!;
    const focusModel = vi.fn();
    const focusDel = vi.fn();
    (selBtn as any).focus = focusModel;
    (delBtn as any).focus = focusDel;
    focusAi?.(0);
    focusAi?.(1);
    expect(focusModel).toHaveBeenCalledTimes(1);
    expect(focusDel).toHaveBeenCalledTimes(1);

    // Click Delete all -> Confirm -> deletes c1, skips 404 c2, refreshes list
    delBtn.props.onClick();
    expect(textOf(root)).toContain("Delete all 2 saved conversations?");
    await findAll(root, "form")[0]!.props.onSubmit({ preventDefault: vi.fn() });
    await flush();
    expect(h.deleteConversation).toHaveBeenCalledWith("c1");
    expect(h.deleteConversation).toHaveBeenCalledWith("c2");
    expect(onFlash).toHaveBeenCalledWith("Deleted 1 saved conversation.");
    expect(textOf(root)).toContain("No saved conversations.");

    dispose();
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
    const dispose = render(() => createComponent(ProfileAiPanel as any, {}) as any, root);
    await flush();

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
