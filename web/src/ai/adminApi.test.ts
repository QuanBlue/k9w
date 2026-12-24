import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setCsrfToken } from "../api";
import {
  checkDraft,
  checkMetrics,
  checkModel,
  deleteAiConfig,
  deleteMetricsSecret,
  deleteSharedKey,
  deleteStoredConversations,
  deleteUserKey,
  getAdminAi,
  getStoredConversations,
  getUserKeys,
  listModels,
  putAiConfig,
  putMetricsSecret,
  putSharedKey,
  putUserKey,
} from "./adminApi";

interface Call {
  url: string;
  method: string;
  body: unknown;
}

function mockFetch(responses: Response[] = []) {
  const calls: Call[] = [];
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    calls.push({
      url,
      method: init?.method ?? "GET",
      body: typeof init?.body === "string" ? JSON.parse(init.body) : undefined,
    });
    return responses.shift() ?? new Response("{}", { status: 200 });
  });
  return calls;
}

describe("ai/adminApi", () => {
  beforeEach(() => setCsrfToken("csrf-tok"));
  afterEach(() => {
    setCsrfToken("");
    vi.unstubAllGlobals();
  });

  it("getAdminAi, putAiConfig, and deleteAiConfig normalize the returned view", async () => {
    const calls = mockFetch([
      new Response(JSON.stringify({}), { status: 200 }),
      new Response(JSON.stringify({}), { status: 200 }),
      new Response(JSON.stringify({}), { status: 200 }),
    ]);

    const v1 = await getAdminAi();
    const v2 = await putAiConfig({ enabled: true, providers: [], models: [] } as any);
    const v3 = await deleteAiConfig();

    expect(v1.source).toBe("none");
    expect(v2.source).toBe("none");
    expect(v3.source).toBe("none");
    expect(calls[0]).toMatchObject({ url: expect.stringContaining("/api/admin/ai"), method: "GET" });
    expect(calls[1]).toMatchObject({ url: expect.stringContaining("/api/admin/ai/config"), method: "PUT" });
    expect(calls[2]).toMatchObject({ url: expect.stringContaining("/api/admin/ai/config"), method: "DELETE" });
  });

  it("shared keys and model check encode provider id", async () => {
    const calls = mockFetch();
    await putSharedKey("my/prov", "sk-123");
    await deleteSharedKey("my/prov");
    await checkModel("my/prov", "gpt-4");

    expect(calls[0]).toEqual({ url: expect.stringContaining("/api/admin/ai/providers/my%2Fprov/key"), method: "PUT", body: { key: "sk-123" } });
    expect(calls[1]).toEqual({ url: expect.stringContaining("/api/admin/ai/providers/my%2Fprov/key"), method: "DELETE", body: undefined });
    expect(calls[2]).toEqual({ url: expect.stringContaining("/api/admin/ai/providers/my%2Fprov/check"), method: "POST", body: { model: "gpt-4" } });
  });

  it("metrics secret and check hit expected endpoints", async () => {
    const calls = mockFetch();
    const req = { url: "http://prom", authType: "bearer", username: "", caPEM: "", insecureSkipTLSVerify: false, timeout: "5s", secret: "s" };
    await putMetricsSecret("sec");
    await deleteMetricsSecret();
    await checkMetrics(req);

    expect(calls[0]).toEqual({ url: expect.stringContaining("/api/admin/ai/metrics/secret"), method: "PUT", body: { secret: "sec" } });
    expect(calls[1]).toEqual({ url: expect.stringContaining("/api/admin/ai/metrics/secret"), method: "DELETE", body: undefined });
    expect(calls[2]).toEqual({ url: expect.stringContaining("/api/admin/ai/metrics/check"), method: "POST", body: req });
  });

  it("personal user keys default missing providers to [] and encode provider id", async () => {
    const calls = mockFetch([
      new Response(JSON.stringify({}), { status: 200 }),
      new Response(JSON.stringify({ providers: [{ id: "p1", label: "P1", type: "openai", allowUserKeys: true, hasOwnKey: false, hasSharedKey: false }] }), { status: 200 }),
    ]);

    await expect(getUserKeys()).resolves.toEqual([]);
    await expect(getUserKeys()).resolves.toHaveLength(1);
    await putUserKey("a b", "sk-user");
    await deleteUserKey("a b");

    expect(calls[2]).toEqual({ url: expect.stringContaining("/api/ai/keys/a%20b"), method: "PUT", body: { key: "sk-user" } });
    expect(calls[3]).toEqual({ url: expect.stringContaining("/api/ai/keys/a%20b"), method: "DELETE", body: undefined });
  });

  it("listModels and checkDraft call admin model endpoints", async () => {
    const calls = mockFetch([
      new Response(JSON.stringify({}), { status: 200 }),
      new Response(JSON.stringify({ models: [{ id: "m1" }] }), { status: 200 }),
      new Response(JSON.stringify({ ok: true }), { status: 200 }),
    ]);
    const req = { type: "openai", baseURL: "https://api.example.com", allowInsecure: false };

    await expect(listModels(req)).resolves.toEqual([]);
    await expect(listModels(req)).resolves.toEqual([{ id: "m1" }]);
    await checkDraft({ ...req, model: "m1" });

    expect(calls[0]).toEqual({ url: expect.stringContaining("/api/admin/ai/models"), method: "POST", body: req });
    expect(calls[2]).toEqual({ url: expect.stringContaining("/api/admin/ai/check-draft"), method: "POST", body: { ...req, model: "m1" } });
  });

  it("getStoredConversations normalizes defaults and deleteStoredConversations encodes user", async () => {
    const calls = mockFetch([
      new Response(JSON.stringify({}), { status: 200 }),
      new Response(JSON.stringify({ store: "file", users: [{ user: "alice", count: 2, bytes: 100 }] }), { status: 200 }),
      new Response("{}", { status: 200 }),
    ]);

    await expect(getStoredConversations()).resolves.toEqual({ store: "off", users: [] });
    await expect(getStoredConversations()).resolves.toEqual({ store: "file", users: [{ user: "alice", count: 2, bytes: 100 }] });
    await deleteStoredConversations("alice@example.com");

    expect(calls[2]).toEqual({ url: expect.stringContaining("/api/admin/ai/conversations/alice%40example.com"), method: "DELETE", body: undefined });
  });
});

describe("ai/adminApi: reset with the keys", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("asks the server to delete the console keys too", async () => {
    const calls = mockFetch();
    await deleteAiConfig(true);
    expect(calls[0]).toMatchObject({ url: expect.stringMatching(/\/api\/admin\/ai\/config\?resetKeys=true$/), method: "DELETE" });
  });
});
