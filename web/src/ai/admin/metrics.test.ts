import { createRoot } from "solid-js";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, setCsrfToken } from "../../api";
import { checkMetrics, deleteMetricsSecret, putMetricsSecret } from "../adminApi";
import {
  changeSummary,
  cursorRows,
  editMetrics,
  emptyProm,
  fromDoc,
  normalizeView,
  problemAt,
  promMoved,
  promTimeoutProblem,
  promURLProblem,
  sameForm,
  setMetricsOn,
  toDoc,
  validate,
  type AdminAIView,
  type AIConfigDoc,
  type PromDoc,
} from "./form";
import { createAiAdminStore, type AiAdminApi } from "./store";

const prom = (o: Partial<PromDoc> = {}): PromDoc => ({ url: "http://prometheus.monitoring:9090", authType: "none", username: "", caPEM: "", insecureSkipTLSVerify: false, timeout: "10s", allowRawPromQL: false, ...o });

const doc = (p: PromDoc | null): AIConfigDoc => ({
  providers: [{ id: "local", label: "", type: "openai", baseURL: "http://ollama:11434/v1", allowInsecure: true, redact: true, allowUserKeys: false, models: [{ id: "qwen", label: "", effort: "", maxTokens: 0 }] }],
  allowedGroups: ["k9w:super-admin"],
  limits: { requestsPerMinute: 0, tokensPerDay: 0, toolCallsPerTurn: 25 },
  ownKeyLimits: { requestsPerMinute: 0, tokensPerDay: 0 },
  groupLimits: {},
  userLimits: {},
  guard: "standard",
  metrics: { prometheus: p },
});

const view = (p: PromDoc | null, secret: AdminAIView["metricsSecret"] = ""): AdminAIView =>
  normalizeView({ enabled: true, source: "web", config: doc(p), groups: ["k9w:super-admin"], writable: true, metricsSecret: secret });

describe("the Prometheus part of the form", () => {
  it("is off when the document has none, and round-trips when it has one", () => {
    expect(fromDoc(doc(null)).metrics).toBeNull();
    expect(fromDoc(undefined).metrics).toBeNull();
    expect(toDoc(fromDoc(doc(null))).metrics).toEqual({ prometheus: null });
    const f = fromDoc(doc(prom({ authType: "basic", username: "ops", allowRawPromQL: true })));
    expect(f.metrics).toMatchObject({ url: "http://prometheus.monitoring:9090", authType: "basic", username: "ops", allowRawPromQL: true });
    expect(toDoc(f).metrics?.prometheus).toEqual(prom({ authType: "basic", username: "ops", allowRawPromQL: true }));
  });

  it("shows the default timeout as empty and sends it as 10s", () => {
    const f = fromDoc(doc(prom()));
    expect(f.metrics!.timeout).toBe("");
    expect(toDoc(f).metrics?.prometheus?.timeout).toBe("10s");
    expect(toDoc(editMetrics(f, { timeout: " 30s " })).metrics?.prometheus?.timeout).toBe("30s");
  });

  it("drops the user name unless the authentication is basic", () => {
    const f = editMetrics(fromDoc(doc(prom({ authType: "basic", username: "ops" }))), { authType: "bearer" });
    expect(toDoc(f).metrics?.prometheus?.username).toBe("");
  });

  it("connects and disconnects, and says so in the summary", () => {
    const off = fromDoc(doc(null));
    const on = editMetrics(setMetricsOn(off, true), { url: "https://prom.example.com" });
    expect(on.metrics).toEqual({ ...emptyProm(), url: "https://prom.example.com" });
    expect(sameForm(off, on)).toBe(false);
    expect(changeSummary(off, on)).toEqual(["connect a Prometheus"]);
    expect(changeSummary(on, off)).toEqual(["disconnect the Prometheus"]);
    expect(changeSummary(on, editMetrics(on, { timeout: "20s" }))).toEqual(["change the metrics source"]);
    expect(setMetricsOn(on, true).metrics).toBe(on.metrics);
    expect(editMetrics(off, { url: "x" })).toBe(off);
  });

  it("has a row for the keys j and k", () => {
    const ids = cursorRows(fromDoc(doc(null))).map((r) => r.id);
    expect(ids.indexOf("aia-row-metrics")).toBe(ids.indexOf("aia-row-guard") + 1);
  });
});

describe("what the form checks of the Prometheus", () => {
  const problems = (p: Partial<PromDoc>) => validate(fromDoc(doc(prom(p))), ["k9w:super-admin"]);

  it("takes http and https, and nothing else", () => {
    for (const ok of ["http://prometheus:9090", "https://prom.example.com/prometheus", "http://10.0.0.5:9090/"]) expect(promURLProblem(ok)).toBe("");
    for (const bad of ["", "   ", "prometheus:9090", "ftp://x", "file:///etc/passwd", "http://u:p@x", "http://x/?a=b", "http://x/#f", "javascript:alert(1)", "http://" + "a".repeat(600)]) {
      expect(promURLProblem(bad), bad).not.toBe("");
    }
  });

  it("reports each problem at its field", () => {
    expect(problems({})).toEqual([]);
    expect(problemAt(problems({ url: "ftp://x" }), "metrics.url")).toMatch(/http or https/);
    expect(problemAt(problems({ url: "" }), "metrics.url")).toMatch(/required/);
    expect(problemAt(problems({ authType: "digest" }), "metrics.authType")).not.toBe("");
    expect(problemAt(problems({ authType: "basic", username: "" }), "metrics.username")).toMatch(/required/);
    expect(problemAt(problems({ authType: "basic", username: "a:b" }), "metrics.username")).not.toBe("");
    expect(problems({ authType: "basic", username: "ops" })).toEqual([]);
    expect(problemAt(problems({ timeout: "5m" }), "metrics.timeout")).toMatch(/1s to 60s/);
    expect(problemAt(problems({ timeout: "soon" }), "metrics.timeout")).not.toBe("");
    expect(problemAt(problems({ caPEM: "not a certificate" }), "metrics.caPEM")).toMatch(/PEM/);
    expect(problems({ caPEM: "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----" })).toEqual([]);
  });

  it("checks nothing when no Prometheus is connected", () => {
    expect(validate(fromDoc(doc(null)), ["k9w:super-admin"])).toEqual([]);
  });

  it("parses the timeout like the server", () => {
    for (const ok of ["", "1s", "10s", "60s", "1m", "1500ms", "0.5m"]) expect(promTimeoutProblem(ok), ok).toBe("");
    for (const bad of ["0s", "61s", "2m", "10", "-5s", "1h", "10 s", "s"]) expect(promTimeoutProblem(bad), bad).not.toBe("");
  });

  it("knows when a save moves the Prometheus to another server (the stored secret is then deleted)", () => {
    const saved = prom({ authType: "bearer" });
    expect(promMoved(prom({ authType: "bearer" }), saved)).toBe(false);
    expect(promMoved(prom({ authType: "bearer", url: "http://PROMETHEUS.monitoring:9090/" }), saved)).toBe(false);
    expect(promMoved(prom({ authType: "bearer", url: "http://other:9090" }), saved)).toBe(true);
    expect(promMoved(prom({ authType: "basic" }), saved)).toBe(true);
    expect(promMoved(prom(), null)).toBe(false);
    expect(promMoved(null, saved)).toBe(false);
  });
});

describe("the store: the secret and the test", () => {
  function setup(v: AdminAIView, over: Partial<AiAdminApi> = {}) {
    const calls: string[] = [];
    const secrets: string[] = [];
    const reqs: unknown[] = [];
    const api: AiAdminApi = {
      get: async () => (calls.push("get"), v),
      put: async (d) => (calls.push("put"), { ...v, config: d }),
      reset: async () => v,
      setKey: async () => undefined,
      deleteKey: async () => undefined,
      check: async () => ({ ok: true, ms: 1 }),
      models: async () => [],
      checkDraft: async () => ({ ok: true, latencyMs: 1 }),
      setMetricsSecret: async (s) => (calls.push("setMetricsSecret"), void secrets.push(s)),
      deleteMetricsSecret: async () => void calls.push("deleteMetricsSecret"),
      checkMetrics: async (r) => (calls.push("checkMetrics"), reqs.push(r), { ok: true, ms: 12, version: "2.54.1" }),
      ...over,
    };
    const st = createRoot(() => createAiAdminStore(api));
    const flash = vi.fn();
    st.flashTo(flash);
    return { calls, secrets, reqs, st, flash };
  }

  it("sends the secret once, clears the field, and keeps it nowhere", async () => {
    const { st, calls, secrets, flash } = setup(view(prom({ authType: "bearer" }), "none"));
    await st.reload();
    const field = { value: "  s3cr3t-token  " };
    expect(await st.setMetricsSecret(field)).toBe(true);
    expect(secrets).toEqual(["s3cr3t-token"]);
    expect(field.value).toBe("");
    expect(flash).toHaveBeenLastCalledWith("Prometheus secret saved: it is never shown again", "ok");
    expect(calls).toContain("get"); // the state is read again
    expect(JSON.stringify([st.view(), st.form(), flash.mock.calls])).not.toContain("s3cr3t");
  });

  it("refuses an empty or odd secret without a request, and a secret for a Prometheus that is not saved with authentication", async () => {
    const { st, secrets, flash } = setup(view(prom({ authType: "bearer" })));
    await st.reload();
    expect(await st.setMetricsSecret({ value: "  " })).toBe(false);
    expect(flash).toHaveBeenLastCalledWith("Prometheus secret: enter the key", "warn");
    expect(await st.setMetricsSecret({ value: "bad\u0001secret" })).toBe(false);
    expect(secrets).toEqual([]);
    const none = setup(view(prom({ authType: "none" })));
    await none.st.reload();
    expect(await none.st.setMetricsSecret({ value: "abc" })).toBe(false);
    expect(none.flash).toHaveBeenLastCalledWith(expect.stringMatching(/save the configuration first/), "warn");
    expect(none.secrets).toEqual([]);
  });

  it("says what the server refused", async () => {
    const { st, flash } = setup(view(prom({ authType: "bearer" })), {
      setMetricsSecret: async () => {
        throw new ApiError(403, "admin_required", "x");
      },
    });
    await st.reload();
    const field = { value: "tok" };
    expect(await st.setMetricsSecret(field)).toBe(false);
    expect(flash).toHaveBeenLastCalledWith(expect.stringMatching(/^Prometheus secret not saved: .*k9w:super-admin/), "err");
    expect(field.value).toBe("");
  });

  it("deletes the secret", async () => {
    const { st, calls, flash } = setup(view(prom({ authType: "bearer" }), "web"));
    await st.reload();
    expect(await st.deleteMetricsSecret()).toBe(true);
    expect(calls).toContain("deleteMetricsSecret");
    expect(flash).toHaveBeenLastCalledWith("Prometheus secret deleted", "ok");
  });

  it("tests the Prometheus as typed; a typed secret goes in that one request and the field is not kept", async () => {
    const { st, reqs } = setup(view(prom({ authType: "bearer" }), "web"));
    await st.reload();
    st.edit((f) => editMetrics(f, { url: "https://prom.example.com", timeout: "", caPEM: "  " }));
    const field = { value: "typed-secret" };
    await st.checkMetrics(field);
    expect(reqs).toEqual([{ url: "https://prom.example.com", authType: "bearer", username: "", caPEM: "", insecureSkipTLSVerify: false, timeout: "10s", secret: "typed-secret" }]);
    expect(st.metricsCheck()).toEqual({ state: "ok", ms: 12, version: "2.54.1" });
    // Without a typed secret none is sent (the server uses the stored one for the saved server).
    await st.checkMetrics({ value: "" });
    expect(reqs[1]).not.toHaveProperty("secret");
    expect(JSON.stringify([st.view(), st.form()])).not.toContain("typed-secret");
  });

  it("shows a failed test with its reason, and a refused request", async () => {
    const { st } = setup(view(prom()), { checkMetrics: async () => ({ ok: false, error: "the Prometheus server refused the credentials (HTTP 401)" }) });
    await st.reload();
    await st.checkMetrics(null);
    expect(st.metricsCheck()).toEqual({ state: "err", error: "the Prometheus server refused the credentials (HTTP 401)" });
    const bad = setup(view(prom()), {
      checkMetrics: async () => {
        throw new ApiError(400, "bad_request", "url: scheme must be http or https");
      },
    });
    await bad.st.reload();
    await bad.st.checkMetrics(null);
    expect(bad.st.metricsCheck()).toEqual({ state: "err", error: "url: scheme must be http or https" });
    const odd = setup(view(prom()));
    await odd.st.reload();
    await odd.st.checkMetrics({ value: "bad\u0001" });
    expect(odd.st.metricsCheck()).toMatchObject({ state: "err" });
    expect(odd.reqs).toEqual([]);
  });

  it("does not test while no Prometheus is connected", async () => {
    const { st, reqs } = setup(view(null));
    await st.reload();
    await st.checkMetrics(null);
    expect(reqs).toEqual([]);
    expect(st.metricsCheck()).toBeNull();
  });

  it("saves the Prometheus with the rest of the document, and sends it as a document without any secret", async () => {
    const { st } = setup(view(null));
    await st.reload();
    st.edit((f) => editMetrics(setMetricsOn(f, true), { url: "http://prom:9090", authType: "bearer" }));
    expect(st.problems()).toEqual([]);
    expect(st.changes()).toContain("connect a Prometheus");
    expect(Object.keys(toDoc(st.form()).metrics!.prometheus!)).not.toContain("secret");
    expect(await st.save()).toBe(true);
    st.edit((f) => editMetrics(f, { url: "" }));
    expect(st.problems().map((p) => p.path)).toEqual(["metrics.url"]);
    expect(await st.save()).toBe(false);
  });
});

describe("the calls", () => {
  afterEach(() => vi.unstubAllGlobals());
  function fake(answer: unknown = {}) {
    const calls: { url: string; method: string; body?: string }[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string, init: RequestInit) => {
        calls.push({ url, method: init.method ?? "GET", body: init.body as string | undefined });
        return new Response(JSON.stringify(answer), { status: 200, headers: { "content-type": "application/json" } });
      }),
    );
    setCsrfToken("t");
    return calls;
  }

  it("put the secret in the body of one PUT, delete it with DELETE, and test with a POST", async () => {
    const put = fake();
    await putMetricsSecret("tok-123");
    expect(put[0]).toMatchObject({ method: "PUT", url: "/api/admin/ai/metrics/secret" });
    expect(JSON.parse(put[0]!.body!)).toEqual({ secret: "tok-123" });
    const del = fake();
    await deleteMetricsSecret();
    expect(del[0]).toMatchObject({ method: "DELETE", url: "/api/admin/ai/metrics/secret" });
    expect(del[0]!.body).toBeUndefined();
    const chk = fake({ ok: true, ms: 3 });
    await checkMetrics({ url: "http://p:9090", authType: "none", username: "", caPEM: "", insecureSkipTLSVerify: false, timeout: "10s" });
    expect(chk[0]).toMatchObject({ method: "POST", url: "/api/admin/ai/metrics/check" });
  });
});
