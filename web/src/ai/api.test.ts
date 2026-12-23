import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, setCsrfToken } from "../api";
import { deleteConversation, getAiInfo, getConversation, listConversations, renameConversation } from "./api";

function mockFetch(handler: (url: string, init?: RequestInit) => Response | Promise<Response>) {
  const calls: { url: string; init?: RequestInit }[] = [];
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    calls.push({ url, init });
    return handler(url, init);
  });
  return calls;
}

describe("ai/api", () => {
  afterEach(() => {
    setCsrfToken("");
    vi.unstubAllGlobals();
  });

  it("getAiInfo normalizes missing optional fields", async () => {
    mockFetch(() => new Response(JSON.stringify({}), { status: 200 }));
    await expect(getAiInfo()).resolves.toEqual({
      models: [],
      readOnly: false,
      toolCallsPerTurn: 0,
      userKeys: false,
      questionLog: "off",
    });
  });

  it("getAiInfo preserves provided values", async () => {
    const models = [{ ref: "p/m", label: "M" }];
    mockFetch(() => new Response(JSON.stringify({ models, readOnly: true, toolCallsPerTurn: 5, userKeys: true, questionLog: "all" }), { status: 200 }));
    await expect(getAiInfo()).resolves.toEqual({
      models,
      readOnly: true,
      toolCallsPerTurn: 5,
      userKeys: true,
      questionLog: "all",
    });
  });

  it("getAiInfo returns null on 403 feature_disabled and rethrows other errors", async () => {
    mockFetch(() => new Response(JSON.stringify({ error: { code: "feature_disabled", message: "off" } }), { status: 403 }));
    await expect(getAiInfo()).resolves.toBeNull();

    mockFetch(() => new Response(JSON.stringify({ error: { code: "forbidden", message: "denied" } }), { status: 403 }));
    await expect(getAiInfo()).rejects.toBeInstanceOf(ApiError);

    mockFetch(() => new Response(JSON.stringify({ error: { code: "feature_disabled", message: "off" } }), { status: 500 }));
    await expect(getAiInfo()).rejects.toBeInstanceOf(ApiError);
  });

  it("listConversations, getConversation, renameConversation, and deleteConversation hit encoded endpoints", async () => {
    setCsrfToken("csrf-1");
    const calls = mockFetch(() => new Response(JSON.stringify({ conversations: [] }), { status: 200 }));

    await listConversations();
    await getConversation("a/b c");
    await renameConversation("a/b c", "New Title");
    await deleteConversation("a/b c");

    expect(calls[0]!.url).toContain("/api/ai/conversations");
    expect(calls[1]!.url).toContain("/api/ai/conversations/a%2Fb%20c");
    expect(calls[2]!.url).toContain("/api/ai/conversations/a%2Fb%20c");
    expect(calls[2]!.init?.method).toBe("PATCH");
    expect(calls[2]!.init?.body).toBe(JSON.stringify({ title: "New Title" }));
    expect(calls[3]!.url).toContain("/api/ai/conversations/a%2Fb%20c");
    expect(calls[3]!.init?.method).toBe("DELETE");
  });
});
