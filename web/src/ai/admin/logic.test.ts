// Edge-case behavior tests for form.ts, models.ts, and store.ts.
import { afterEach, describe, expect, it, vi } from "vitest";
import { createRoot, createSignal } from "solid-js";
import { ApiError } from "../../api";
import {
  addListedModels,
  addModelProblem,
  addProvider,
  addRow,
  aiErrorText,
  appendModel,
  baseURLProblem,
  changeSummary,
  editMetrics,
  editOwnKeyLimits,
  emptyModel,
  emptyProm,
  emptyProvider,
  normalizeView,
  fromDoc,
  hasProblemUnder,
  keyStateText,
  limitText,
  MAX_MODELS,
  MAX_PROVIDERS,
  problemAt,
  promURLProblem,
  resetTarget,
  setMetricsOn,
  statusLine,
  toDoc,
  toggleGroup,
  typeLabel,
  usageLines,
  validate,
  type AdminAIView,
} from "./form";
import { createModelList, modelsStatus, planList, sameBase, storedKey } from "./models";
import { createAiAdminStore, realApi, type AiAdminApi } from "./store";

const baseView = (over: Partial<AdminAIView> = {}): AdminAIView =>
  ({
    enabled: true,
    writable: true,
    source: "web",
    file: "",
    userKeys: {},
    usageStore: "memory",
  config: {
    providers: [
      {
        id: "p1",
        label: "P1",
        type: "openai",
        baseURL: "",
        allowInsecure: false,
        redact: true,
        allowUserKeys: false,
        models: [{ id: "m1", label: "M1", effort: "", maxTokens: 0 }],
      },
    ],
    allowedGroups: [],
    limits: { requestsPerMinute: 0, tokensPerDay: 0, toolCallsPerTurn: 0 },
    ownKeyLimits: { requestsPerMinute: 0, tokensPerDay: 0 },
    groupLimits: {},
    userLimits: {},
    guard: "standard",
  },
  keys: { p1: "web" },
  metricsSecret: "",
  groups: ["devs"],
  usage: [],
  usageSince: "2026-01-01T00:00:00Z",
  ...over,
} as AdminAIView);

function fakeApi(over: Partial<AiAdminApi> = {}): AiAdminApi {
  const v = baseView();
  return {
    get: vi.fn(async () => v),
    put: vi.fn(async () => v),
    reset: vi.fn(async () => v),
    setKey: vi.fn(async () => ({})),
    deleteKey: vi.fn(async () => ({})),
    check: vi.fn(async () => ({ ok: true as const, ms: 12 })),
    models: vi.fn(async () => []),
    checkDraft: vi.fn(async () => ({ ok: true as const, latencyMs: 15 })),
    setMetricsSecret: vi.fn(async () => ({})),
    deleteMetricsSecret: vi.fn(async () => ({})),
    checkMetrics: vi.fn(async () => ({ ok: true as const, ms: 10 })),
    ...over,
  };
}

describe("form.ts edge cases", () => {
  it("formats type labels, key states, reset targets, status lines, limits, and usage lines", () => {
    expect(typeLabel("openai-compatible")).toBe("OpenAI compatible");
    expect(typeLabel("custom-type")).toBe("custom-type");

    expect(keyStateText("web")).toBe("web");
    expect(keyStateText("file")).toBe("file");
    expect(keyStateText("stale")).toContain("needs re-entry");
    expect(keyStateText(undefined)).toBe("none");

    expect(resetTarget(baseView({ file: "/etc/ai.yaml" }))).toBe("the file /etc/ai.yaml");
    expect(resetTarget(baseView({ file: undefined }))).toBe("an empty configuration (no provider)");

    expect(statusLine(baseView({ source: "file", file: undefined })).sourceText).toBe("the configuration file");
    expect(limitText(undefined)).toBe("unlimited");
    expect(usageLines({ ...baseView(), usage: undefined as any })).toEqual([]);
  });

  it("handles partial documents in fromDoc and invalid numeric fields in toDoc", () => {
    const f = fromDoc({
      providers: [
        {
          // Exercise every ?? fallback on provider and model.
          id: undefined as any,
          label: undefined as any,
          type: undefined as any,
          baseURL: undefined as any,
          allowInsecure: false,
          redact: true,
          allowUserKeys: false,
          models: [{ id: undefined as any, label: undefined as any, effort: undefined as any, maxTokens: 0, contextTokens: 16000, priceIn: 1.5, priceOut: 3 }],
        },
      ],
      groupLimits: {
        b: { requestsPerMinute: 2, tokensPerDay: 0 },
        a: { requestsPerMinute: 1, tokensPerDay: 0 },
        c: { requestsPerMinute: 3, tokensPerDay: 0 },
      },
      limits: { requestsPerMinute: 0, tokensPerDay: 0, toolCallsPerTurn: 0, compactAt: 80, keepToolResults: 5 },
      metrics: { prometheus: { ...emptyProm(), timeout: undefined as any } },
    });
    expect(f.groupLimits.map((r) => r.name)).toEqual(["a", "b", "c"]);
    expect(f.providers[0]!.type).toBe("anthropic");
    expect(f.metrics?.timeout).toBe("");

    // toDoc turns unparseable counts/prices into -1.
    const badForm = editOwnKeyLimits(f, { requestsPerMinute: "abc" });
    badForm.providers[0]!.models[0]!.priceIn = "bad";
    badForm.providers[0]!.models[0]!.priceOut = "bad";
    const doc = toDoc(badForm);
    expect(doc.ownKeyLimits.requestsPerMinute).toBe(-1);
    expect(doc.providers[0]!.models[0]!.priceIn).toBe(-1);
    expect(doc.providers[0]!.models[0]!.priceOut).toBe(-1);
    expect(doc.limits.compactAt).toBe(80);
    expect(doc.limits.keepToolResults).toBe(5);
  });

  it("validates contextTokens, URLs, provider/model counts, large PEM, and empty row names", () => {
    let f = addProvider(fromDoc(null));
    expect(addModelProblem(f, 0, { ...emptyModel(), id: "m", contextTokens: "abc" })).toContain("context tokens");
    expect(addModelProblem(f, 0, { ...emptyModel(), id: "m", contextTokens: "100" })).toContain("context tokens");
    f = appendModel(f, 0, { ...emptyModel(), id: "m", contextTokens: "32000" });
    expect(f.providers[0]!.models[0]!.contextTokens).toBe("32000");

    expect(promURLProblem("not a url")).toBe("not a valid URL");
    expect(promURLProblem("mailto:user@example.com")).toBe("missing host");
    expect(baseURLProblem("mailto:user@example.com", true)).toBe("missing host");

    // setMetricsOn(f, true) preserves existing metrics.
    const m1 = editMetrics(setMetricsOn(f, true), { url: "https://prom.local" });
    expect(setMetricsOn(m1, true).metrics?.url).toBe("https://prom.local");

    // addListedModels: out-of-range provider, and preserving non-empty draft rows by any field.
    expect(addListedModels(f, 99, [{ id: "x" }]).added).toBe(0);
    const withPartial = {
      ...f,
      providers: [
        {
          ...f.providers[0]!,
          models: [
            { ...emptyModel(), label: "lbl" },
            { ...emptyModel(), effort: "low" },
            { ...emptyModel(), maxTokens: "1024" },
            { ...emptyModel(), contextTokens: "8192" },
            { ...emptyModel(), priceIn: "1" },
            { ...emptyModel(), priceOut: "2" },
          ],
        },
      ],
    };
    expect(addListedModels(withPartial, 0, [{ id: "new-m" }]).form.providers[0]!.models).toHaveLength(7);

    // toggleGroup deduplicates already-present group.
    const g1 = toggleGroup(f, "devs", true);
    expect(toggleGroup(g1, "devs", true).allowedGroups).toEqual(["devs"]);

    // Too many providers, too many models, >64KiB PEM, empty row name.
    const big = {
      ...setMetricsOn(addRow(fromDoc(null), "groupLimits", "   "), true),
      providers: Array.from({ length: MAX_PROVIDERS + 1 }, (_, i) => ({
        ...emptyProvider(),
        id: `p${i}`,
        models: Array.from({ length: i === 0 ? MAX_MODELS + 1 : 1 }, (_, j) => ({ ...emptyModel(), id: `m${j}` })),
      })),
    };
    big.metrics!.caPEM = "-----BEGIN CERTIFICATE-----\n" + "A".repeat(65600) + "\n-----END CERTIFICATE-----";
    const ps = validate(big);
    expect(problemAt(ps, "providers")).toContain(`at most ${MAX_PROVIDERS}`);
    expect(problemAt(ps, "providers.0.models")).toContain(`at most ${MAX_MODELS}`);
    expect(problemAt(ps, "metrics.caPEM")).toContain("64 KiB");
    expect(problemAt(ps, "groupLimits.0.name")).toBe("enter a name");
    expect(problemAt(ps, "nonexistent")).toBe("");
    expect(hasProblemUnder(ps, "providers")).toBe(true);
    expect(hasProblemUnder(ps, "metrics")).toBe(true);
    expect(hasProblemUnder(ps, "userLimits")).toBe(false);
  });

  it("summarizes new unnamed provider and own-key limit changes, and formats all error variants", () => {
    const before = fromDoc(null);
    const after = editOwnKeyLimits(addProvider(before), { requestsPerMinute: "5" });
    const summary = changeSummary(before, after);
    expect(summary).toContain("add provider (new)");
    expect(summary).toContain("change the own-key limits");

    expect(aiErrorText("raw failure")).toBe("raw failure");
    expect(aiErrorText(new ApiError(429, "rate_limited", "slow down", 12))).toBe("too many attempts, try again in 12 s");
    expect(aiErrorText(new ApiError(429, "rate_limited", "slow down"))).toBe("too many attempts, try again in a few s");
    expect(aiErrorText(new ApiError(503, "ai_unavailable", ""))).toContain("not available on this server");
    expect(aiErrorText(new ApiError(0, "other", "network lost"))).toBe("network lost");
  });
});

describe("models.ts edge cases", () => {
  afterEach(() => vi.useRealTimers());

  it("compares default base URLs, stored file keys, unknown provider type, and status strings", () => {
    expect(sameBase("openai", "", "https://api.openai.com/v1/")).toBe(true);
    expect(sameBase("anthropic", "", "https://api.anthropic.com")).toBe(true);
    expect(sameBase("openai-compatible", "", "")).toBe(true);

    const p = { ...emptyProvider(), id: "p1", type: "openai", baseURL: "" };
    const saved = { id: "p1", label: "", type: "openai", baseURL: "", allowInsecure: false, redact: true, allowUserKeys: false, models: [] };
    expect(storedKey(p, saved, "file")).toBe(true);

    expect(planList({ ...p, type: "unknown" }, { typedKey: false, tick: 0, saved: undefined, keyState: undefined })).toEqual({
      sig: "none:",
      hint: "",
    });

    expect(modelsStatus({ kind: "idle", hint: "enter key" })).toBe("enter key");
    expect(modelsStatus({ kind: "loading" })).toBe("loading…");
    expect(modelsStatus({ kind: "err", error: "boom" })).toBe("boom");
    expect(modelsStatus({ kind: "ok", models: [] })).toContain("no model");
    expect(modelsStatus({ kind: "ok", models: [{ id: "a" }] })).toBe("1 model");
    expect(modelsStatus({ kind: "ok", models: [{ id: "a" }, { id: "b" }] })).toBe("2 models");
  });

  it("handles refresh without req, transition to no-req plan, and stale rejection", async () => {
    vi.useFakeTimers();
    let rejectFirst!: (e: Error) => void;
    let call = 0;
    const run = vi.fn(() => {
      call++;
      if (call === 1) return new Promise<never>((_, rej) => (rejectFirst = rej));
      return Promise.resolve([{ id: "m2" }]);
    });

    let setPlan!: (v: ReturnType<typeof planList>) => void;
    let list!: ReturnType<typeof createModelList>;
    const dispose = createRoot((d) => {
      const [plan, set] = createSignal<ReturnType<typeof planList>>({ sig: "none:need", hint: "need key" });
      setPlan = set;
      list = createModelList({ plan, run, delay: 10 });
      return d;
    });

    // refresh() when plan has no req is a no-op.
    list.refresh();
    expect(run).not.toHaveBeenCalled();

    // Switch to a valid plan -> starts loading after debounce.
    setPlan({ sig: "ok:1", hint: "", req: { type: "openai", baseURL: "", allowInsecure: false } });
    vi.advanceTimersByTime(10);
    expect(run).toHaveBeenCalledTimes(1);

    // Switch back to no-req plan while first request is in flight -> resets to idle and invalidates first request.
    setPlan({ sig: "none:gone", hint: "gone" });
    expect(list.state()).toEqual({ kind: "idle", hint: "gone" });

    // Rejecting the stale first request must not overwrite idle state.
    rejectFirst(new Error("stale"));
    await Promise.resolve();
    await Promise.resolve();
    expect(list.state()).toEqual({ kind: "idle", hint: "gone" });
    dispose();
  });
});

describe("store.ts edge cases", () => {
  afterEach(() => vi.restoreAllMocks());

  it("covers reload error when loaded, plural save problems, reset failure, refreshStatus rejection, and readOnly/busy guards", async () => {
    let getCalls = 0;
    const api = fakeApi({
      get: vi.fn(async () => {
        getCalls++;
        if (getCalls === 2) throw new Error("reload failed");
        return baseView();
      }),
      put: vi.fn(async () => baseView()),
      reset: vi.fn(async () => {
        throw new Error("reset failed");
      }),
      refreshStatus: vi.fn(async () => {
        throw new Error("me failed");
      }),
    });

    const store = createRoot(() => createAiAdminStore(api));
    await store.reload();
    expect(store.view()).not.toBeNull();

    // Second reload fails while view is already loaded -> sets error (not loadError).
    await store.reload();
    expect(store.error()).toBe("reload failed");
    expect(store.loadError()).toBeNull();

    // Save with 2+ problems shows plural message.
    store.edit((f) => ({
      ...f,
      providers: [
        { ...emptyProvider(), id: "BAD ID", models: [] },
      ],
    }));
    expect(await store.save()).toBe(false);
    expect(store.error()).toContain("fields need a fix");

    // Discard and save successfully; refreshStatus rejection is swallowed.
    store.discard();
    expect(await store.save()).toBe(true);

    // Reset failure returns false; reset success also swallows refreshStatus rejection.
    expect(await store.reset()).toBe(false);
    (api.reset as any).mockResolvedValueOnce(baseView());
    expect(await store.reset()).toBe(true);

    // readOnly when writable === false blocks key and metrics secret operations.
    const roApi = fakeApi({ get: vi.fn(async () => baseView({ writable: false })) });
    const roStore = createRoot(() => createAiAdminStore(roApi));
    await roStore.reload();
    expect(roStore.readOnly()).toBe(true);
    expect(await roStore.deleteKey("p1")).toBe(false);
    expect(await roStore.setMetricsSecret({ value: "s" })).toBe(false);
    expect(await roStore.deleteMetricsSecret()).toBe(false);
  });

  it("covers key/metrics failures, empty providers, liveCheck non-numeric maxTokens, checkMetrics basic auth, and concurrent check guard", async () => {
    let resolveCheck!: (v: { ok: true; ms: number }) => void;
    const api = fakeApi({
      get: vi.fn(async () => baseView({ config: { ...baseView().config, providers: undefined as any } })),
      deleteKey: vi.fn(async () => {
        throw new Error("cannot delete key");
      }),
      deleteMetricsSecret: vi.fn(async () => {
        throw new Error("cannot delete secret");
      }),
      checkMetrics: vi.fn(async () => ({ ok: true as const, ms: 9 })),
      check: vi.fn(() => new Promise<any>((res) => (resolveCheck = res))),
    });

    const store = createRoot(() => createAiAdminStore(api));
    const flash = vi.fn();
    store.flashTo(flash);
    await store.reload();

    // setKey when providers is undefined -> "not saved yet".
    // A failed re-read keeps the form and says why.
    (api.get as any).mockRejectedValueOnce(new Error("gone for now"));
    await store.reload();
    expect(store.error()).toContain("gone for now");
    expect(store.view()).toBeDefined();
    expect(await store.setKey("p1", { value: "sk-123" })).toBe(false);
    expect(flash).toHaveBeenLastCalledWith(expect.stringContaining("not saved yet"), "warn");

    // deleteKey failure goes to the toast.
    expect(await store.deleteKey("p1")).toBe(false);
    expect(flash).toHaveBeenLastCalledWith("key of p1 not deleted: cannot delete key", "err");

    // deleteMetricsSecret failure goes to the toast.
    expect(await store.deleteMetricsSecret()).toBe(false);
    expect(flash).toHaveBeenLastCalledWith("Prometheus secret not deleted: cannot delete secret", "err");

    // setKey with invalid/empty key field reports the problem from sendKey.
    (api.get as any).mockResolvedValueOnce(baseView());
    await store.reload();
    expect(await store.setKey("p1", { value: "   " })).toBe(false);
    expect(flash).toHaveBeenLastCalledWith(expect.stringMatching(/^key of p1: ./), "warn");

    // checkDraft with non-numeric maxTokens falls back to 0 (omitted).
    await store.checkDraft({
      req: { type: "openai", baseURL: "", allowInsecure: false },
      model: { id: "m1", effort: "", maxTokens: "bad" },
    });
    expect(api.checkDraft).toHaveBeenCalledWith({ type: "openai", baseURL: "", allowInsecure: false, model: "m1" });

    // checkMetrics with basic auth, custom timeout, and no version in response.
    store.edit((f) => editMetrics(setMetricsOn(f, true), { url: "https://prom.local", authType: "basic", username: "u", timeout: "5s" }));
    await store.checkMetrics();
    expect(api.checkMetrics).toHaveBeenCalledWith(expect.objectContaining({ username: "u", timeout: "5s" }));
    expect(store.metricsCheck()).toEqual({ state: "ok", ms: 9, version: "" });

    // Concurrent check() for the same model is ignored while running.
    const p1 = store.check("p1", "m1");
    await store.check("p1", "m1");
    expect(api.check).toHaveBeenCalledTimes(1);
    resolveCheck({ ok: true, ms: 5 });
    await p1;
    expect(store.checks()["p1/m1"]).toEqual({ state: "ok", ms: 5 });
  });

  it("realApi.refreshStatus calls /api/me", async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify({ username: "a", groups: [], features: {}, csrfToken: "" }), { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);
    await realApi.refreshStatus!();
    expect(fetchMock).toHaveBeenCalledWith(expect.stringContaining("/api/me"), expect.any(Object));
    vi.unstubAllGlobals();
  });

  it("fromDoc/toDoc/addListedModels cover priceIn, priceOut, and optional compactAt/keepToolResults", () => {
    const f = fromDoc({
      providers: [
        {
          id: "p1",
          label: "P1",
          type: "openai",
          baseURL: "",
          allowInsecure: false,
          redact: true,
          allowUserKeys: false,
          models: [
            { id: "m1", label: "M1", effort: "", maxTokens: 0, contextTokens: 64000, priceIn: 2.5, priceOut: 7.5 },
            {} as any,
          ],
        },
        { id: "p2" } as any,
      ],
      limits: { requestsPerMinute: 0, tokensPerDay: 0, toolCallsPerTurn: 0 },
    });
    expect(f.providers[0]!.models[0]!.priceIn).toBe("2.5");
    expect(f.providers[0]!.models[0]!.priceOut).toBe("7.5");
    expect(f.providers[0]!.models[1]!.id).toBe("");

    // toDoc with undefined compactAt / keepToolResults / contextTokens vs set
    const doc = toDoc({
      ...f,
      providers: [{ ...f.providers[0]!, models: [{ id: "m1", label: "M1", effort: "", maxTokens: "" }] }],
      limits: { requestsPerMinute: "", tokensPerDay: "", toolCallsPerTurn: "" },
    });
    expect(doc.limits.compactAt).toBeUndefined();
    expect(doc.limits.keepToolResults).toBeUndefined();
    expect(doc.providers[0]!.models[0]!.contextTokens).toBeUndefined();

    const doc2 = toDoc({
      ...f,
      limits: { requestsPerMinute: "", tokensPerDay: "", toolCallsPerTurn: "", compactAt: "80", keepToolResults: "3" },
    });
    expect(doc2.limits.compactAt).toBe(80);
    expect(doc2.limits.keepToolResults).toBe(3);

    // addListedModels keeps rows that have only priceIn or priceOut set, and drops completely empty rows with undefined optionals
    const withPriceOnly = fromDoc({
      providers: [
        {
          id: "p1",
          label: "P1",
          type: "openai",
          baseURL: "",
          allowInsecure: false,
          redact: true,
          allowUserKeys: false,
          models: [
            { id: "", label: "", effort: "", maxTokens: 0, priceIn: 1 },
            { id: "", label: "", effort: "", maxTokens: 0, priceOut: 2 },
            { id: "", label: "", effort: "", maxTokens: 0 },
          ],
        },
      ],
    });
    const res = addListedModels(withPriceOnly, 0, [{ id: "m2" }]);
    expect(res.added).toBe(1);
    expect(res.form.providers[0]!.models).toHaveLength(3);
  });
});

describe("AI admin store before a page takes its messages", () => {
  it("reports a failed delete by its result alone", async () => {
    const st = createRoot(() => createAiAdminStore({ get: async () => baseView(), deleteKey: vi.fn(async () => Promise.reject(new Error("no"))) } as unknown as AiAdminApi));
    await st.reload();
    await expect(st.deleteKey("p1")).resolves.toBe(false);
  });
});

describe("the answer of the server and the store before it", () => {
  it("keeps the optional notices of a view and leaves out the ones the server did not send", () => {
    const full = normalizeView({ overriddenFields: ["limits"], fileFields: ["guard"], staleGroups: ["gone"], configWarning: "bad limit" });
    expect(full).toMatchObject({ overriddenFields: ["limits"], fileFields: ["guard"], staleGroups: ["gone"], configWarning: "bad limit" });
    expect(Object.keys(normalizeView({}))).not.toEqual(expect.arrayContaining(["overriddenFields", "fileFields", "staleGroups", "configWarning"]));
  });

  it("disconnects the Prometheus with setMetricsOn(false)", () => {
    const on = setMetricsOn(fromDoc(baseView().config), true);
    expect(on.metrics).toEqual(emptyProm());
    expect(setMetricsOn(on, false).metrics).toBeNull();
  });

  it("is read-only before the first load and names a provider without an id", async () => {
    const flash = vi.fn();
    const store = createRoot(() => createAiAdminStore(fakeApi({ get: vi.fn(async () => baseView()) })));
    store.flashTo(flash);
    expect(store.readOnly()).toBe(true);
    await store.reload();
    expect(await store.setKey("", { value: "sk-1" })).toBe(false);
    expect(flash).toHaveBeenCalledWith("save the configuration first: the provider (no id) is not saved yet", "warn");
  });
});
