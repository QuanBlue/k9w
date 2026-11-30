// The add row of a provider: what it refuses before asking the provider, what it appends, the
// provider part of a live check, and the live check through the store.

import { createRoot } from "solid-js";
import { describe, expect, it } from "vitest";
import { addModelProblem, appendModel, fromDoc, MAX_MODELS, type AIConfigDoc, type AdminAIView, type FModel } from "./form";
import { checkPlan } from "./models";
import { createAiAdminStore, type AiAdminApi } from "./store";

const draft = (o: Partial<FModel> = {}): FModel => ({ id: "gpt-x", label: "", effort: "", maxTokens: "", ...o });

const cfg = (): AIConfigDoc => ({
  providers: [
    {
      id: "lm",
      label: "LM",
      type: "openai-compatible",
      baseURL: "http://100.64.0.7:20130/v1",
      allowInsecure: true,
      redact: true,
      allowUserKeys: false,
      models: [{ id: "have", label: "", effort: "", maxTokens: 0 }],
    },
  ],
  allowedGroups: [],
  limits: { requestsPerMinute: 0, tokensPerDay: 0, toolCallsPerTurn: 0 },
  ownKeyLimits: { requestsPerMinute: 0, tokensPerDay: 0 },
  groupLimits: {},
  userLimits: {},
  guard: "standard",
});
const form = () => fromDoc(cfg());

describe("addModelProblem", () => {
  it("accepts a fresh id and keeps the others out", () => {
    expect(addModelProblem(form(), 0, draft())).toBe("");
    expect(addModelProblem(form(), 0, draft({ id: "  " }))).toMatch(/enter the model id/);
    expect(addModelProblem(form(), 0, draft({ id: "" }))).toMatch(/enter the model id/);
    expect(addModelProblem(form(), 0, draft({ id: "x".repeat(129) }))).toMatch(/at most 128/);
    expect(addModelProblem(form(), 0, draft({ id: "a\u0001b" }))).toMatch(/control/);
    expect(addModelProblem(form(), 5, draft())).toMatch(/gone/);
  });
  it("refuses a duplicate, also with spaces around it", () => {
    expect(addModelProblem(form(), 0, draft({ id: "have" }))).toMatch(/in the list already/);
    expect(addModelProblem(form(), 0, draft({ id: " have " }))).toMatch(/in the list already/);
  });
  it("checks label, effort and max tokens like the model rows", () => {
    expect(addModelProblem(form(), 0, draft({ effort: "huge" }))).toMatch(/effort/);
    expect(addModelProblem(form(), 0, draft({ effort: "high", maxTokens: "1024" }))).toBe("");
    for (const t of ["255", "128001", "-1", "1.5", "abc"]) expect(addModelProblem(form(), 0, draft({ maxTokens: t }))).toMatch(/max tokens/);
    expect(addModelProblem(form(), 0, draft({ label: "l".repeat(81) }))).toMatch(/label/);
  });
  it("stops at the model limit", () => {
    let f = form();
    for (let i = f.providers[0]!.models.length; i < MAX_MODELS; i++) f = appendModel(f, 0, draft({ id: `m${i}` }));
    expect(f.providers[0]!.models).toHaveLength(MAX_MODELS);
    expect(addModelProblem(f, 0, draft({ id: "one-more" }))).toMatch(/at most 32/);
  });
});

describe("appendModel", () => {
  it("appends the trimmed model at the end and leaves the rest alone", () => {
    const f = appendModel(form(), 0, draft({ id: " gpt-x ", label: " GPT X ", effort: "low", maxTokens: " 2048 " }));
    expect(f.providers[0]!.models).toEqual([
      { id: "have", label: "", effort: "", maxTokens: "" },
      { id: "gpt-x", label: "GPT X", effort: "low", maxTokens: "2048" },
    ]);
  });
  it("adds nothing for a draft the checks refuse", () => {
    const f = form();
    expect(appendModel(f, 0, draft({ id: "" }))).toBe(f);
    expect(appendModel(f, 0, draft({ id: "have" }))).toBe(f);
  });
});

describe("checkPlan", () => {
  const p = () => form().providers[0]!;
  it("builds the provider part of the request, with the stored key only for the saved provider", () => {
    const saved = cfg().providers[0];
    expect(checkPlan(p(), { typedKey: false, saved, keyState: "web" }).req).toEqual({ type: "openai-compatible", baseURL: "http://100.64.0.7:20130/v1", allowInsecure: true, providerId: "lm" });
    expect(checkPlan(p(), { typedKey: true, saved: undefined, keyState: "none" }).req).toEqual({ type: "openai-compatible", baseURL: "http://100.64.0.7:20130/v1", allowInsecure: true });
    // another address than the saved one: no providerId, so the server never sends the stored key there
    const moved = { ...p(), baseURL: "http://other:1/v1" };
    expect(checkPlan(moved, { typedKey: false, saved, keyState: "web" }).req).not.toHaveProperty("providerId");
  });
  it("says what is missing", () => {
    expect(checkPlan({ ...p(), baseURL: "" }, { typedKey: false, saved: undefined, keyState: undefined }).problem).toMatch(/base URL/);
    expect(checkPlan({ ...p(), allowInsecure: false }, { typedKey: false, saved: undefined, keyState: undefined }).problem).toMatch(/insecure/);
    expect(checkPlan({ ...p(), type: "anthropic", baseURL: "" }, { typedKey: false, saved: undefined, keyState: "none" }).problem).toMatch(/key/);
    expect(checkPlan({ ...p(), type: "anthropic", baseURL: "" }, { typedKey: true, saved: undefined, keyState: "none" }).problem).toBe("");
    expect(checkPlan({ ...p(), type: "nope" }, { typedKey: true, saved: undefined, keyState: "none" }).problem).toMatch(/type/);
  });
  it("lets openai go without a key (the server tells a refusal)", () => {
    expect(checkPlan({ ...p(), type: "openai", baseURL: "" }, { typedKey: false, saved: undefined, keyState: "none" }).problem).toBe("");
  });
});

describe("the live check through the store", () => {
  const view = (): AdminAIView => ({ enabled: true, source: "web", config: cfg(), keys: { lm: "web" }, userKeys: {}, groups: [], usage: [], usageSince: "", file: "", writable: true, storeProblem: "" });
  function setup(draftAnswer: Awaited<ReturnType<AiAdminApi["checkDraft"]>>) {
    const calls: unknown[] = [];
    const api: AiAdminApi = {
      get: async () => view(),
      put: async () => view(),
      reset: async () => view(),
      setKey: async () => ({}),
      deleteKey: async () => ({}),
      check: async () => ({ ok: true, ms: 1 }),
      models: async () => [],
      checkDraft: async (req) => (calls.push(req), draftAnswer),
      setMetricsSecret: async () => undefined,
      deleteMetricsSecret: async () => undefined,
      checkMetrics: async () => ({ ok: true, ms: 1 }),
    };
    return { st: createRoot(() => createAiAdminStore(api)), calls };
  }
  const input = (key = "") => ({ req: { type: "openai-compatible", baseURL: "http://h/v1", allowInsecure: true }, model: { id: " m1 ", effort: "low", maxTokens: "512" }, field: { value: key } });

  it("sends the typed key in the one request, with the model as trimmed numbers", async () => {
    const { st, calls } = setup({ ok: true, latencyMs: 12 });
    const field = { value: " sk-typed " };
    await st.checkDraft({ ...input(), field });
    expect(calls).toEqual([{ type: "openai-compatible", baseURL: "http://h/v1", allowInsecure: true, apiKey: "sk-typed", model: "m1", effort: "low", maxTokens: 512 }]);
    expect(field.value).toBe(" sk-typed "); // left as it is
  });
  it("sends no key when none is typed, and no empty effort or tokens", async () => {
    const { st, calls } = setup({ ok: true, latencyMs: 12 });
    await st.checkDraft({ req: input().req, model: { id: "m1", effort: "", maxTokens: "" } });
    expect(calls).toEqual([{ type: "openai-compatible", baseURL: "http://h/v1", allowInsecure: true, model: "m1" }]);
  });
  it("refuses a key that cannot be one, before any request", async () => {
    const { st, calls } = setup({ ok: true, latencyMs: 1 });
    await expect(st.checkDraft(input("bad\u0001key"))).rejects.toThrow(/the key/);
    expect(calls).toEqual([]);
  });
  it("checks an unsaved model of the row and shows the answer", async () => {
    const ok = setup({ ok: true, latencyMs: 33 });
    await ok.st.check("lm", "new", input());
    expect(ok.st.checks()["lm/new"]).toEqual({ state: "ok", ms: 33 });
    const bad = setup({ ok: false, error: "not_found (HTTP 404 Not Found): unknown model or wrong base URL" });
    await bad.st.check("lm", "new", input());
    expect(bad.st.checks()["lm/new"]).toMatchObject({ state: "err", error: expect.stringContaining("not_found") });
  });
  it("tells an unsaved model without a draft to fill the provider in", async () => {
    const { st, calls } = setup({ ok: true, latencyMs: 1 });
    await st.reload();
    await st.check("lm", "new");
    expect(st.checks()["lm/new"]).toMatchObject({ state: "err" });
    expect(calls).toEqual([]);
  });
});
