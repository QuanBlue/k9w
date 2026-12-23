import { createRoot } from "solid-js";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, setCsrfToken } from "../../api";
import { finishStepUp, stepUpPending } from "../../auth/stepup";
import { completions, parseCommand } from "../../command";
import { actionFor, bindingsFor, type KeyCtx } from "../../keys";
import { Registry } from "../../resources";
import { DISCOVERY } from "../../test/fixtures";
import { deleteSharedKey, putAiConfig, putSharedKey, putUserKey } from "../adminApi";
import { sendKey, takeKey } from "../keyinput";
import { anyUserKeys, keyRows } from "../keys/rows";
import { firstUsable, keyNote, pickUsable, UNAVAILABLE } from "../models";
import type { ModelInfo } from "../wire";
import {
  addProvider,
  appendModel,
  addRow,
  aiErrorText,
  baseURLProblem,
  changeSummary,
  cursorRows,
  editLimits,
  editModel,
  editProvider,
  editRow,
  freeGroups,
  fromDoc,
  keyProblem,
  keyStateText,
  limitText,
  normalizeView,
  parseCount,
  problemAt,
  removeModel,
  removeProvider,
  removeRow,
  rowNameProblem,
  sameForm,
  statusLine,
  toDoc,
  toggleGroup,
  usageLines,
  usageNote,
  validate,
  type AdminAIView,
  type AIConfigDoc,
  type CheckResult,
} from "./form";
import { createAiAdminStore, type AiAdminApi } from "./store";

const doc = (o: Partial<AIConfigDoc> = {}): AIConfigDoc => ({
  providers: [
    {
      id: "claude",
      label: "Claude",
      type: "anthropic",
      baseURL: "",
      allowInsecure: false,
      redact: true,
      allowUserKeys: true,
      models: [{ id: "claude-opus-5-5", label: "Claude Opus 5.5", effort: "medium", maxTokens: 0 }],
    },
  ],
  allowedGroups: ["k9w:editor", "k9w:super-admin"],
  limits: { requestsPerMinute: 0, tokensPerDay: 0, toolCallsPerTurn: 25 },
  ownKeyLimits: { requestsPerMinute: 0, tokensPerDay: 0 },
  groupLimits: { "k9w:viewer": { requestsPerMinute: 5, tokensPerDay: 200000 } },
  userLimits: { alice: { requestsPerMinute: 0, tokensPerDay: 0 } },
  guard: "standard",
  questionLog: "refused",
  metrics: { prometheus: null },
  ...o,
});

const view = (o: Partial<AdminAIView> = {}): AdminAIView => ({
  enabled: true,
  source: "web",
  config: doc(),
  keys: { claude: "web" },
  userKeys: { claude: 3 },
  groups: ["k9w:super-admin", "k9w:editor", "k9w:viewer"],
  usage: [{ user: "alice", requestsLastMinute: 1, tokensToday: 18230, ownKeyTokensToday: 0 }],
  usageSince: "2026-11-29T05:00:00Z",
  file: "/etc/k9w/ai.yaml",
  writable: true,
  storeProblem: "",
  ...o,
});

const GROUPS = ["k9w:super-admin", "k9w:editor", "k9w:viewer"];

describe("form <-> document", () => {
  it("round-trips a document, 0 shown as empty", () => {
    const f = fromDoc(doc());
    expect(f.limits).toEqual({ requestsPerMinute: "", tokensPerDay: "", toolCallsPerTurn: "25" });
    expect(f.groupLimits).toEqual([{ name: "k9w:viewer", limits: { requestsPerMinute: "5", tokensPerDay: "200000" } }]);
    expect(toDoc(f)).toEqual(doc());
  });
  it("fills what an empty configuration lacks", () => {
    const d = doc();
    d.providers[0]!.allowInsecure = true;
    expect(fromDoc(d).providers[0]!.allowInsecure).toBe(true);
    const e = fromDoc({} as Partial<AIConfigDoc>);
    expect(e.providers).toEqual([]);
    expect(fromDoc(null).groupLimits).toEqual([]);
    expect(toDoc(e).limits.toolCallsPerTurn).toBe(0);
  });
  it("compares forms by meaning, not by the text typed", () => {
    const a = fromDoc(doc());
    expect(sameForm(a, editLimits(a, { requestsPerMinute: "0" }))).toBe(true);
    expect(sameForm(a, editLimits(a, { requestsPerMinute: " " }))).toBe(true);
    expect(sameForm(a, editLimits(a, { requestsPerMinute: "7" }))).toBe(false);
    expect(sameForm(a, editProvider(a, 0, { label: "  Claude " }))).toBe(true);
  });
  it("edits rows and models without touching the others", () => {
    let f = fromDoc(doc());
    f = addProvider(f);
    expect(f.providers[1]!.models).toEqual([]);
    f = appendModel(f, 1, { id: "m1", label: "", effort: "", maxTokens: "" });
    f = appendModel(f, 1, { id: "m2", label: "", effort: "", maxTokens: "4000" });
    f = editModel(f, 1, 1, { maxTokens: "5000" });
    expect(f.providers[1]!.models.map((m) => m.id)).toEqual(["m1", "m2"]);
    expect(f.providers[0]).toEqual(fromDoc(doc()).providers[0]);
    f = removeModel(f, 1, 0);
    expect(f.providers[1]!.models).toHaveLength(1);
    f = removeProvider(f, 1);
    expect(f.providers).toHaveLength(1);
    f = addRow(f, "userLimits", "bob");
    f = editRow(f, "userLimits", 1, { tokensPerDay: "100" });
    expect(toDoc(f).userLimits.bob).toEqual({ requestsPerMinute: 0, tokensPerDay: 100 });
    expect(toDoc(removeRow(f, "userLimits", 1)).userLimits).toEqual(doc().userLimits);
    expect(toDoc(toggleGroup(f, "k9w:viewer", true)).allowedGroups).toEqual(["k9w:editor", "k9w:super-admin", "k9w:viewer"]);
    expect(toDoc(toggleGroup(f, "k9w:super-admin", false)).allowedGroups).toEqual(["k9w:editor"]);
  });
  it("stops at the limits of the document", () => {
    let f = fromDoc(null);
    for (let i = 0; i < 20; i++) f = addProvider(f);
    expect(f.providers).toHaveLength(16);
    for (let i = 0; i < 40; i++) f = appendModel(f, 0, { id: `m${i}`, label: "", effort: "", maxTokens: "" });
    expect(f.providers[0]!.models).toHaveLength(32);
  });
  it("lists the cursor rows in screen order with their ids", () => {
    const f = appendModel(fromDoc(doc()), 0, { id: "m2", label: "", effort: "", maxTokens: "" });
    expect(cursorRows(f).map((r) => r.id)).toEqual([
      "aia-row-enabled",
      "aia-row-p0",
      "aia-row-p0m0",
      "aia-row-p0m1",
      "aia-row-groups",
      "aia-row-guard",
      "aia-row-qlog",
      "aia-row-metrics",
      "aia-row-lim-global",
      "aia-row-lim-own",
      "aia-row-lg0",
      "aia-row-lu0",
    ]);
    expect(cursorRows(f, false).map((r) => r.id)).toEqual(["aia-row-enabled"]);
  });
  it("lists the changes in words", () => {
    const a = fromDoc(doc());
    expect(changeSummary(a, a)).toEqual([]);
    let b = editModel(a, 0, 0, { effort: "high" });
    b = addProvider(editProvider(b, 0, { id: "claude" }));
    b = editProvider(b, 1, { id: "ollama" });
    b = toggleGroup(b, "k9w:viewer", true);
    b = editLimits(b, { tokensPerDay: "9" });
    expect(changeSummary(a, b)).toEqual(["add provider ollama", "change provider claude", "change the allowed groups", "change the global limits"]);
    expect(changeSummary(b, removeProvider(a, 0))).toContain("delete provider ollama");
  });
});

describe("validation mirrors the server", () => {
  const ok = fromDoc(doc());
  const paths = (f = ok) => validate(f, GROUPS).map((p) => p.path);
  it("accepts the contract's example", () => {
    expect(validate(ok, GROUPS)).toEqual([]);
    expect(validate(fromDoc(null), GROUPS)).toEqual([]);
  });
  it("checks provider ids, types and uniqueness", () => {
    expect(paths(editProvider(ok, 0, { id: "" }))).toEqual(["providers.0.id"]);
    for (const id of ["Claude", "-x", "a_b", "a".repeat(33), "has space"]) expect(paths(editProvider(ok, 0, { id }))).toEqual(["providers.0.id"]);
    for (const id of ["a", "0", "claude-2", "a".repeat(32)]) expect(paths(editProvider(ok, 0, { id }))).toEqual([]);
    expect(paths(editProvider(ok, 0, { type: "gemini" }))).toEqual(["providers.0.type"]);
    const twice = editProvider(editModel(appendModel(addProvider(ok), 1, { id: "m", label: "", effort: "", maxTokens: "" }), 1, 0, { id: "m" }), 1, { id: "claude" });
    expect(paths(twice)).toEqual(["providers.1.id"]);
  });
  it("checks the base URL", () => {
    expect(baseURLProblem("", false)).toBe("");
    expect(baseURLProblem("https://api.example.com/v1", false)).toBe("");
    expect(baseURLProblem("http://localhost:11434/v1", false)).toMatch(/insecure/);
    expect(baseURLProblem("http://localhost:11434/v1", true)).toBe("");
    expect(baseURLProblem("https://u:p@host/", false)).toMatch(/credentials/);
    expect(baseURLProblem("https://host/v1?x=1", false)).toMatch(/query/);
    expect(baseURLProblem("https://host/v1#a", false)).toMatch(/fragment/);
    expect(baseURLProblem("ftp://host", false)).toMatch(/scheme/);
    expect(baseURLProblem("not a url", false)).toMatch(/valid URL/);
    expect(paths(editProvider(ok, 0, { baseURL: "http://x" }))).toEqual(["providers.0.baseURL"]);
  });
  it("checks models: at least one, unique ids, effort, max tokens", () => {
    expect(paths(removeModel(ok, 0, 0))).toEqual(["providers.0.models"]);
    expect(paths(editModel(ok, 0, 0, { id: "" }))).toEqual(["providers.0.models.0.id"]);
    expect(paths(editModel(appendModel(ok, 0, { id: "other", label: "", effort: "", maxTokens: "" }), 0, 1, { id: "claude-opus-5-5" }))).toEqual(["providers.0.models.1.id"]);
    expect(paths(editModel(ok, 0, 0, { effort: "ultra" }))).toEqual(["providers.0.models.0.effort"]);
    for (const e of ["", "low", "medium", "high", "xhigh", "max"]) expect(paths(editModel(ok, 0, 0, { effort: e }))).toEqual([]);
    for (const t of ["", "0", "256", "128000"]) expect(paths(editModel(ok, 0, 0, { maxTokens: t }))).toEqual([]);
    for (const t of ["255", "128001", "-1", "1.5", "abc"]) expect(paths(editModel(ok, 0, 0, { maxTokens: t }))).toEqual(["providers.0.models.0.maxTokens"]);
  });
  it("checks the context window of a model and the compaction limits", () => {
    for (const t of ["", "0", "8000", "2000000"]) expect(paths(editModel(ok, 0, 0, { contextTokens: t }))).toEqual([]);
    for (const t of ["7999", "2000001", "-1", "1.5", "abc"]) expect(paths(editModel(ok, 0, 0, { contextTokens: t }))).toEqual(["providers.0.models.0.contextTokens"]);
    for (const t of ["", "50", "95"]) expect(paths(editLimits(ok, { compactAt: t }))).toEqual([]);
    for (const t of ["49", "96", "x"]) expect(paths(editLimits(ok, { compactAt: t }))).toEqual(["limits.compactAt"]);
    for (const t of ["", "1", "50"]) expect(paths(editLimits(ok, { keepToolResults: t }))).toEqual([]);
    for (const t of ["51", "x", "-1"]) expect(paths(editLimits(ok, { keepToolResults: t }))).toEqual(["limits.keepToolResults"]);
  });
  it("sends the new settings only when set, and reads them back", () => {
    const f = editLimits(editModel(ok, 0, 0, { contextTokens: "200000" }), { compactAt: "60", keepToolResults: "10" });
    const d = toDoc(f);
    expect(d.providers[0]!.models[0]).toMatchObject({ contextTokens: 200000 });
    expect(d.limits).toMatchObject({ compactAt: 60, keepToolResults: 10 });
    expect(toDoc(ok).limits).not.toHaveProperty("compactAt");
    expect(toDoc(ok).providers[0]!.models[0]).not.toHaveProperty("contextTokens");
    const undef = editLimits(editModel(ok, 0, 0, { contextTokens: undefined }), { compactAt: undefined, keepToolResults: undefined });
    expect(toDoc(undef).limits).not.toHaveProperty("compactAt");
    expect(toDoc(undef).limits).not.toHaveProperty("keepToolResults");
    expect(toDoc(undef).providers[0]!.models[0]).not.toHaveProperty("contextTokens");
    const back = fromDoc(d);
    expect(back.providers[0]!.models[0]!.contextTokens).toBe("200000");
    expect(back.limits).toMatchObject({ compactAt: "60", keepToolResults: "10" });
  });
  it("checks groups, counts and rows", () => {
    expect(problemAt(validate(toggleGroup(ok, "k9w:ghost", true), GROUPS), "allowedGroups")).toMatch(/not in the group allowlist/);
    expect(paths(editLimits(ok, { requestsPerMinute: "-1" }))).toEqual(["limits.requestsPerMinute"]);
    expect(paths(editLimits(ok, { tokensPerDay: "1e3" }))).toEqual(["limits.tokensPerDay"]);
    for (const t of ["101", "x", "-1"]) expect(paths(editLimits(ok, { toolCallsPerTurn: t }))).toEqual(["limits.toolCallsPerTurn"]);
    for (const t of ["", "1", "100"]) expect(paths(editLimits(ok, { toolCallsPerTurn: t }))).toEqual([]);
    expect(paths(editRow(ok, "groupLimits", 0, { requestsPerMinute: "x" }))).toEqual(["groupLimits.0.requestsPerMinute"]);
    expect(paths({ ...ok, userLimits: [{ name: "Bad Name", limits: { requestsPerMinute: "", tokensPerDay: "" } }] })).toEqual(["userLimits.0.name"]);
    expect(paths({ ...ok, groupLimits: [...ok.groupLimits, ...ok.groupLimits] })).toEqual(["groupLimits.1.name"]);
    expect(paths({ ...ok, groupLimits: [{ name: "k9w:nope", limits: ok.limits }] })).toEqual(["groupLimits.0.name"]);
  });
  it("names what a new limit row may be", () => {
    expect(rowNameProblem(ok, "groupLimits", "k9w:editor", GROUPS)).toBe("");
    expect(rowNameProblem(ok, "groupLimits", "k9w:viewer", GROUPS)).toMatch(/has a row/);
    expect(rowNameProblem(ok, "groupLimits", "k9w:x", GROUPS)).toMatch(/not in the group/);
    expect(rowNameProblem(ok, "userLimits", "bob", GROUPS)).toBe("");
    expect(rowNameProblem(ok, "userLimits", "alice", GROUPS)).toMatch(/has a row/);
    expect(rowNameProblem(ok, "userLimits", "", GROUPS)).toBe("enter a name");
    expect(rowNameProblem(ok, "userLimits", "Bob", GROUPS)).toMatch(/only a-z/);
    expect(freeGroups(ok, GROUPS)).toEqual(["k9w:super-admin", "k9w:editor"]);
  });
  it("counts like the form says", () => {
    expect([parseCount(""), parseCount(" 12 "), parseCount("0"), parseCount("-1"), parseCount("1.5"), parseCount("9".repeat(16))]).toEqual([0, 12, 0, null, null, null]);
  });
});

describe("view model", () => {
  it("shows 0 as unlimited", () => {
    expect(limitText(0)).toBe("unlimited");
    expect(limitText("")).toBe("unlimited");
    expect(limitText("1500")).toBe("1,500");
    expect(limitText("x")).toBe("");
    expect(limitText("", "default 25")).toBe("default 25");
  });
  it("says whether the assistant is on, where the configuration is from and what reset does", () => {
    const on = statusLine(view());
    expect(on).toMatchObject({ enabled: true, source: "web", canReset: true });
    expect(on.text).toBe("The assistant is on.");
    const off = statusLine(view({ enabled: false, source: "none", file: "" }));
    expect(off.canReset).toBe(false);
    expect(off.text).toMatch(/feature-ai/);
    expect(off.text).toMatch(/--feature-ai/);
    expect(statusLine(view({ source: "file" })).sourceText).toContain("/etc/k9w/ai.yaml");
    expect(statusLine(view({ source: "file" })).canReset).toBe(false);
  });
  it("lists the usage and says it is kept in memory", () => {
    expect(usageLines(view())).toEqual([{ user: "alice", requests: "1", tokens: "18,230", ownTokens: "0" }]);
    expect(usageNote("2026-11-29T05:00:00Z")).toMatch(/^since .+, kept in memory, reset at restart$/);
    expect(usageNote("garbage")).toBe("since garbage, kept in memory, reset at restart");
    expect(usageNote("garbage", "secret")).toBe("since garbage, one count for all of k9w (Secret k9w-ai-usage), tokens kept for two days");
    expect(usageNote("", "file")).toBe("since the start, kept in ai-usage.json, tokens for two days");
  });
  it("is read-only, with the reason, when the server cannot store changes", () => {
    const v = normalizeView({ enabled: true, writable: false, storeProblem: "Secret k9w-ai does not exist" });
    expect(v).toMatchObject({ writable: false, storeProblem: "Secret k9w-ai does not exist" });
    expect(normalizeView({ enabled: true }).writable).toBe(true);
  });
  it("fills what an answer lacks", () => {
    const v = normalizeView({ enabled: true });
    expect(v).toMatchObject({ source: "none", keys: {}, userKeys: {}, groups: [], usage: [], file: "" });
    expect(fromDoc(v.config).providers).toEqual([]);
  });
});

describe("the server's refusals", () => {
  const e = (status: number, code: string, message = "m") => new ApiError(status, code, message);
  it("explains them", () => {
    expect(aiErrorText(e(409, "ai_disabled"))).toMatch(/feature-ai/);
    expect(aiErrorText(e(400, "invalid_config", "providers[0].id: bad"))).toBe("invalid configuration: providers[0].id: bad");
    expect(aiErrorText(e(404, "unknown_provider"))).toMatch(/save the configuration first/);
    expect(aiErrorText(e(409, "store_conflict"))).toMatch(/reload/);
    expect(aiErrorText(e(501, "ai_unavailable", "no store in dev mode"))).toBe("no store in dev mode");
    expect(aiErrorText(e(400, "invalid_key", "too long"))).toMatch(/refused: too long/);
    expect(aiErrorText(e(403, "user_keys_disabled"))).toMatch(/own key/);
    expect(aiErrorText(e(401, "stepup_required"))).toMatch(/two-factor/);
    expect(aiErrorText(e(500, "boom", "x"))).toBe("500 x");
    expect(aiErrorText(new Error("net"))).toBe("net");
  });
});

describe("keys", () => {
  it("checks a typed key like the server", () => {
    expect(keyProblem("")).not.toBe("");
    expect(keyProblem("   ")).not.toBe("");
    expect(keyProblem("sk-ant-abc123")).toBe("");
    expect(keyProblem("a".repeat(512))).toBe("");
    expect(keyProblem("a".repeat(513))).toMatch(/512/);
    expect(keyProblem("ключ")).toMatch(/ASCII/);
    expect(keyProblem("a\nb")).toMatch(/ASCII/);
  });
  it("takes the trimmed key, or says why not", () => {
    expect(takeKey({ value: "  sk-1 \n" })).toEqual({ key: "sk-1" });
    expect(takeKey({ value: "" })).toHaveProperty("problem");
  });
  it("clears the field after a send that worked, and after one that failed", async () => {
    const f = { value: "sk-secret" };
    const seen: string[] = [];
    expect(await sendKey(f, async (k) => void seen.push(k))).toEqual({});
    expect(seen).toEqual(["sk-secret"]);
    expect(f.value).toBe("");
    f.value = "sk-secret";
    await expect(
      sendKey(f, async () => {
        throw new Error("boom");
      }),
    ).rejects.toThrow("boom");
    expect(f.value).toBe("");
  });
  it("does not send a key the form would refuse, and leaves the field alone", async () => {
    const f = { value: "bad\nkey" };
    const send = vi.fn();
    expect(await sendKey(f, send)).toHaveProperty("problem");
    expect(send).not.toHaveBeenCalled();
  });
});

describe("requests and the step-up", () => {
  interface Call {
    url: string;
    method: string;
    body: string | undefined;
    csrf: string | undefined;
  }
  function fake(answers: Response[]) {
    const calls: Call[] = [];
    vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
      const h = init.headers as Record<string, string>;
      calls.push({ url, method: init.method ?? "GET", body: init.body as string | undefined, csrf: h["X-CSRF-Token"] });
      return answers.shift() ?? new Response(null, { status: 204 });
    });
    return calls;
  }
  const err = (status: number, code: string) => new Response(JSON.stringify({ error: { code, message: code } }), { status });
  afterEach(() => {
    vi.unstubAllGlobals();
    finishStepUp(false);
    setCsrfToken("");
  });

  it("repeats a key after the step-up with the same key, and clears the field", async () => {
    setCsrfToken("tok");
    const calls = fake([err(401, "stepup_required")]);
    const field = { value: " sk-live-123 " };
    const done = sendKey(field, (k) => putSharedKey("claude", k));
    await vi.waitFor(() => expect(stepUpPending()).toBe(true));
    expect(field.value).not.toBe(""); // still waiting for the code: the request is not over
    finishStepUp(true);
    await done;
    expect(calls.map((c) => [c.method, c.url])).toEqual([
      ["PUT", "/api/admin/ai/providers/claude/key"],
      ["PUT", "/api/admin/ai/providers/claude/key"],
    ]);
    expect(calls.map((c) => c.body)).toEqual(['{"key":"sk-live-123"}', '{"key":"sk-live-123"}']);
    expect(calls[0]!.csrf).toBe("tok");
    expect(field.value).toBe("");
  });

  it("clears the field when the step-up is cancelled", async () => {
    const calls = fake([err(401, "stepup_required")]);
    const field = { value: "sk-live-123" };
    const done = sendKey(field, (k) => putSharedKey("claude", k));
    const caught = done.catch((e: unknown) => e);
    await vi.waitFor(() => expect(stepUpPending()).toBe(true));
    finishStepUp(false);
    expect(await caught).toMatchObject({ code: "stepup_required" });
    expect(calls).toHaveLength(1);
    expect(field.value).toBe("");
  });

  it("clears the field when the server refuses the key", async () => {
    fake([err(400, "invalid_key")]);
    const field = { value: "sk-live-123" };
    await expect(sendKey(field, (k) => putUserKey("claude", k))).rejects.toMatchObject({ code: "invalid_key" });
    expect(field.value).toBe("");
  });

  it("saves the whole document with a step-up, and deletes a key", async () => {
    const calls = fake([err(401, "stepup_required"), new Response(JSON.stringify(view()), { status: 200 })]);
    const p = putAiConfig(doc());
    await vi.waitFor(() => expect(stepUpPending()).toBe(true));
    finishStepUp(true);
    const v = await p;
    expect(v.config.providers[0]!.id).toBe("claude");
    expect(calls.map((c) => [c.method, c.url])).toEqual([
      ["PUT", "/api/admin/ai/config"],
      ["PUT", "/api/admin/ai/config"],
    ]);
    expect(JSON.parse(calls[1]!.body!)).toEqual(doc());
    const del = fake([]);
    await deleteSharedKey("a b");
    expect(del[0]).toMatchObject({ method: "DELETE", url: "/api/admin/ai/providers/a%20b/key" });
  });
});

describe("the store", () => {
  function setup(v: AdminAIView = view(), over: Partial<AiAdminApi> = {}) {
    const calls: string[] = [];
    const api: AiAdminApi = {
      get: async () => (calls.push("get"), v),
      put: async (d) => (calls.push("put"), { ...v, config: d }),
      reset: async () => (calls.push("reset"), { ...v, source: "file" }),
      setKey: async (p, k) => void calls.push(`setKey ${p} ${k}`),
      deleteKey: async (p) => void calls.push(`deleteKey ${p}`),
      check: async (p, m): Promise<CheckResult> => (calls.push(`check ${p}/${m}`), { ok: true, ms: 412 }),
      models: async () => [],
      checkDraft: async () => ({ ok: true, latencyMs: 1 }),
      setMetricsSecret: async () => undefined,
      deleteMetricsSecret: async () => undefined,
      checkMetrics: async () => ({ ok: true, ms: 1 }),
      ...over,
    };
    const st = createRoot(() => createAiAdminStore(api));
    const flash = vi.fn();
    st.flashTo(flash);
    return { calls, api, st, flash };
  }

  it("loads, tracks edits, discards", async () => {
    const { st } = setup();
    await st.reload();
    expect(st.view()?.source).toBe("web");
    expect(st.dirty()).toBe(false);
    st.edit((f) => editProvider(f, 0, { label: "Claude 2" }));
    expect(st.dirty()).toBe(true);
    expect(st.changes()).toEqual(["change provider claude"]);
    st.discard();
    expect(st.dirty()).toBe(false);
    expect(st.form().providers[0]!.label).toBe("Claude");
  });

  it("says why it cannot load", async () => {
    const { st } = setup(view(), {
      get: async () => {
        throw new ApiError(501, "ai_unavailable", "dev mode has no AI settings");
      },
    });
    await st.reload();
    expect(st.loadError()).toBe("dev mode has no AI settings");
    expect(st.view()).toBeNull();
  });

  it("refuses to save a form with problems and does not call the server", async () => {
    const { st, calls } = setup();
    await st.reload();
    st.edit((f) => editProvider(f, 0, { id: "Bad Id" }));
    expect(st.problems().map((p) => p.path)).toEqual(["providers.0.id"]);
    expect(await st.save()).toBe(false);
    expect(st.error()).toMatch(/needs a fix/);
    expect(calls).toEqual(["get"]);
  });

  it("saves the whole document and takes the answer as the new state", async () => {
    const { st, calls } = setup();
    await st.reload();
    st.edit((f) => editLimits(f, { requestsPerMinute: "10" }));
    expect(await st.save()).toBe(true);
    expect(calls).toEqual(["get", "put"]);
    expect(st.dirty()).toBe(false);
    expect(st.view()?.config.limits.requestsPerMinute).toBe(10);
    expect(st.error()).toBeNull();
  });

  it("shows the server's invalid_config next to the form, keeps the edits, and offers a reload on a conflict", async () => {
    let code = "invalid_config";
    const { st } = setup(view(), {
      put: async () => {
        throw new ApiError(code === "invalid_config" ? 400 : 409, code, "providers[0].baseURL: http needs allowInsecure");
      },
    });
    await st.reload();
    st.edit((f) => editLimits(f, { requestsPerMinute: "10" }));
    expect(await st.save()).toBe(false);
    expect(st.error()).toBe("invalid configuration: providers[0].baseURL: http needs allowInsecure");
    expect(st.conflict()).toBe(false);
    expect(st.dirty()).toBe(true);
    code = "store_conflict";
    await st.save();
    expect(st.conflict()).toBe(true);
    expect(st.busy()).toBe(false);
  });

  it("is read-only while the assistant is off", async () => {
    const { st, calls } = setup(view({ enabled: false, source: "none" }));
    await st.reload();
    expect(st.readOnly()).toBe(true);
    st.edit((f) => editLimits(f, { requestsPerMinute: "10" }));
    expect(await st.save()).toBe(false);
    expect(await st.reset()).toBe(false);
    expect(await st.setKey("claude", { value: "sk-x" })).toBe(false);
    expect(calls).toEqual(["get"]);
  });

  it("resets to the file", async () => {
    const { st, calls } = setup();
    await st.reload();
    expect(await st.reset()).toBe(true);
    expect(calls).toEqual(["get", "reset"]);
    expect(st.view()?.source).toBe("file");
  });

  it("sends a shared key at once, keeps the form's edits, and wipes the field", async () => {
    const { st, calls, flash } = setup(view({ keys: { claude: "none" } }));
    await st.reload();
    st.edit((f) => editLimits(f, { requestsPerMinute: "10" }));
    const field = { value: " sk-ant-xyz " };
    expect(await st.setKey("claude", field)).toBe(true);
    expect(calls).toContain("setKey claude sk-ant-xyz");
    expect(field.value).toBe("");
    // The page says "saved" in the toast; the store only reports problems.
    expect(flash).not.toHaveBeenCalled();
    expect(st.form().limits.requestsPerMinute).toBe("10");
    expect(JSON.stringify([st.error(), st.view()])).not.toContain("sk-ant-xyz");
  });

  it("wipes the field when the key call fails, and says why without the key", async () => {
    const { st, flash } = setup(view(), {
      setKey: async () => {
        throw new ApiError(400, "invalid_key", "not accepted");
      },
    });
    await st.reload();
    const field = { value: "sk-ant-xyz" };
    expect(await st.setKey("claude", field)).toBe(false);
    expect(field.value).toBe("");
    expect(flash).toHaveBeenLastCalledWith("key of claude not saved: the key was refused: not accepted", "err");
    expect(JSON.stringify(flash.mock.calls)).not.toContain("sk-ant-xyz");
  });

  it("does not send a key for a provider that is not saved yet", async () => {
    const { st, calls, flash } = setup();
    await st.reload();
    const field = { value: "sk-ant-xyz" };
    expect(await st.setKey("new-one", field)).toBe(false);
    expect(flash).toHaveBeenLastCalledWith(expect.stringMatching(/new-one is not saved/), "warn");
    expect(calls).toEqual(["get"]);
    expect(field.value).toBe("sk-ant-xyz"); // nothing was sent: the person may still save and retry
  });

  it("deletes a key and refreshes the states", async () => {
    let keys = { claude: "web" } as AdminAIView["keys"];
    const { st, calls, flash } = setup(view(), { get: async () => view({ keys }), deleteKey: async () => void (keys = { claude: "none" }) });
    await st.reload();
    expect(await st.deleteKey("claude")).toBe(true);
    expect(st.view()?.keys.claude).toBe("none");
    expect(flash).not.toHaveBeenCalled();
    expect(calls).toEqual([]);
  });

  it("checks a saved model and shows ok with the time, or the error", async () => {
    let out: CheckResult = { ok: true, ms: 412 };
    const { st, calls } = setup(view(), { check: async () => out });
    await st.reload();
    await st.check("claude", "claude-opus-5-5");
    expect(st.checks()["claude/claude-opus-5-5"]).toEqual({ state: "ok", ms: 412 });
    out = { ok: false, error: "401 from the provider" };
    await st.check("claude", "claude-opus-5-5");
    expect(st.checks()["claude/claude-opus-5-5"]).toEqual({ state: "err", error: "401 from the provider" });
    await st.check("claude", "unsaved-model");
    expect((st.checks()["claude/unsaved-model"] as { error: string }).error).toMatch(/not saved/);
    expect(calls).toEqual(["get"]);
  });

  it("shows a refused check as an error", async () => {
    const { st } = setup(view(), {
      check: async () => {
        throw new ApiError(404, "unknown_provider", "x");
      },
    });
    await st.reload();
    await st.check("claude", "claude-opus-5-5");
    expect(st.checks()["claude/claude-opus-5-5"]).toMatchObject({ state: "err" });
  });
});

describe("model list", () => {
  const m = (o: Partial<ModelInfo>): ModelInfo => ({ ref: "claude/a", label: "A", provider: "claude", redact: true, ...o });
  it("names the key a model uses and greys out the unusable ones", () => {
    expect(keyNote(m({ key: "own" }))).toBe("own key");
    expect(keyNote(m({ key: "shared" }))).toBe("shared key");
    expect(keyNote(m({}))).toBe("");
    expect(keyNote(m({ key: "none", unavailable: true }))).toBe("");
    expect(UNAVAILABLE).toBe("no API key: add yours with :aikeys or ask an admin");
  });
  it("picks a usable model", () => {
    const ms = [m({ ref: "a/x", unavailable: true }), m({ ref: "b/y" }), m({ ref: "b/z" })];
    expect(pickUsable(ms, "a/x")).toBe("b/y");
    expect(pickUsable(ms, "b/z")).toBe("b/z");
    expect(pickUsable(ms, null)).toBe("b/y");
    expect(pickUsable([m({ ref: "a/x", unavailable: true })], "a/x")).toBe("a/x");
    expect(pickUsable([], null)).toBe("");
    expect(firstUsable(ms)).toBe(1);
  });
});

describe("my API keys rows", () => {
  const p = (o: object) => ({ id: "claude", label: "Claude", type: "anthropic", allowUserKeys: true, hasOwnKey: false, hasSharedKey: true, ...o });
  it("says what each provider uses and offers", () => {
    const rows = keyRows([p({ id: "corp", label: "Corp", allowUserKeys: false }), p({}), p({ id: "mine", hasOwnKey: true }), p({ id: "bare", hasSharedKey: false })]);
    expect(rows.map((r) => r.id)).toEqual(["claude", "mine", "bare", "corp"]);
    expect(rows[0]).toMatchObject({ canSet: true, hasOwn: false, action: "Set", state: "no key of yours: the shared key is used" });
    expect(rows[1]).toMatchObject({ hasOwn: true, action: "Replace", state: "your key is set and used" });
    expect(rows[2]!.state).toMatch(/no key: add yours/);
    expect(rows[3]).toMatchObject({ canSet: false, hasOwn: false, state: "shared key only" });
    expect(anyUserKeys([p({ allowUserKeys: false })])).toBe(false);
    expect(anyUserKeys([p({})])).toBe(true);
  });
  it("shows a key entered for another endpoint as needing re-entry", () => {
    const [own, shared] = keyRows([p({ id: "a", ownKeyStale: true }), p({ id: "b", hasSharedKey: false, sharedKeyStale: true, allowUserKeys: false })]);
    expect(own).toMatchObject({ hasOwn: false, action: "Replace" });
    expect(own!.state).toMatch(/enter it again/);
    expect(shared!.state).toMatch(/must be entered again/);
    expect(keyStateText("stale")).toMatch(/needs re-entry/);
  });
});

describe("commands and keys", () => {
  const reg = new Registry(DISCOVERY);
  it(":aiadmin and :admin ai open the AI section", () => {
    expect(parseCommand("aiadmin", reg)).toEqual({ kind: "admin", section: "ai" });
    expect(parseCommand("admin ai", reg)).toEqual({ kind: "admin", section: "ai" });
    expect(completions("admin a", reg, [])).toEqual(["admin ai", "admin audit"]);
  });
  it(":aikeys exists only when the assistant is on", () => {
    expect(parseCommand("aikeys", reg, { ai: true })).toEqual({ kind: "aikeys" });
    expect(parseCommand("aikeys now", reg, { ai: true })).toMatchObject({ kind: "error" });
    expect(parseCommand("aikeys", reg)).toMatchObject({ kind: "error", message: expect.stringContaining("unknown command") });
    expect(completions("aik", reg, [], { ai: true })).toEqual(["aikeys"]);
    expect(completions("aik", reg, [])).toEqual([]);
    expect(completions("aia", reg, [])).toEqual(["aiadmin"]);
  });
  it("binds each key once in the AI section, and 5 jumps to it", () => {
    const ctxs: KeyCtx[] = ["global", "nav", "aiadmin", "admin"];
    const all = bindingsFor(ctxs).flatMap((b) => b.keys);
    expect(new Set(all).size).toBe(all.length);
    const ev = (key: string, ctrlKey = false) => ({ key, ctrlKey, metaKey: false, altKey: false, target: { tagName: "DIV" } as unknown as EventTarget });
    expect(actionFor(ev("5"), ctxs)).toBe("adminSection");
    expect(actionFor(ev("s"), ctxs)).toBe("aiaSave");
    expect(actionFor(ev("w"), ctxs)).toBe("aiaKey");
    expect(actionFor(ev("W"), ctxs)).toBe("aiaKeyDelete");
    expect(actionFor(ev("c"), ctxs)).toBe("aiaCheck");
    expect(actionFor(ev("d", true), ctxs)).toBe("aiaDelete");
    expect(actionFor(ev("C"), ctxs)).toBe("adminConfirm");
  });
});
