// What the thin endpoint functions of api.ts send, and how the client answers failures around them.

import { afterEach, describe, expect, it, vi } from "vitest";
import {
  request,
  setSessionLostHandler,
  adminUnpairMattermost,
  adminUnpairTelegram,
  ApiError,
  cancelTelegramPairCode,
  checkClusterAccess,
  clearClusterShadowed,
  deleteCluster,
  getClusterDebug,
  putClusterDebug,
  confirmMattermostPairing,
  errorText,
  finishTotpChange,
  getHelmValues,
  getNamespaces,
  getPulsesHistory,
  impersonationForbiddenOf,
  listActivity,
  listTelegramPairings,
  removeTotp,
  resetClusterDebug,
  setTelegramNotices,
  testClusterDebug,
  testTelegramNotice,
  unpairMattermost,
} from "./api";

type Sent = [method: string, path: string, body: unknown];

function record(status = 200, body: unknown = {}) {
  const sent: Sent[] = [];
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    sent.push([init.method!, path, init.body ? JSON.parse(init.body as string) : undefined]);
    return new Response(JSON.stringify(body), { status });
  });
  return sent;
}

afterEach(() => {
  setSessionLostHandler(undefined);
  vi.unstubAllGlobals();
});

describe("endpoint functions", () => {
  it.each<[string, () => Promise<unknown>, Sent]>([
    ["Mattermost pairing", () => confirmMattermostPairing("u1"), ["POST", "/api/auth/telegram/confirm", { mmUserId: "u1" }]],
    ["pair code cancel", () => cancelTelegramPairCode(), ["DELETE", "/api/auth/telegram/code", undefined]],
    ["security notices", () => setTelegramNotices(false), ["PUT", "/api/auth/telegram/notices", { security: false }]],
    ["test notice", () => testTelegramNotice(), ["POST", "/api/auth/telegram/notices/test", {}]],
    ["Mattermost unpair", () => unpairMattermost(), ["DELETE", "/api/auth/mattermost", undefined]],
    ["pairings list", () => listTelegramPairings(), ["GET", "/api/admin/telegram/pairings", undefined]],
    ["admin Telegram unpair", () => adminUnpairTelegram("a b"), ["DELETE", "/api/admin/users/a%20b/telegram", undefined]],
    ["admin Mattermost unpair", () => adminUnpairMattermost("a b"), ["DELETE", "/api/admin/users/a%20b/mattermost", undefined]],
    ["access check", () => checkClusterAccess("c1", { refresh: true }), ["GET", "/api/admin/clusters/c1/access/check?refresh=1", undefined]],
    ["cluster delete", () => deleteCluster("c1"), ["DELETE", "/api/admin/clusters/c1", undefined]],
    ["shadowed data clear", () => clearClusterShadowed("c1"), ["DELETE", "/api/admin/clusters/c1/shadowed", undefined]],
    ["debug settings", () => getClusterDebug("c1"), ["GET", "/api/admin/clusters/c1/debug", undefined]],
    ["debug settings save", () => putClusterDebug("c1", { enabled: true } as never), ["PUT", "/api/admin/clusters/c1/debug", { enabled: true }]],
    ["debug reset", () => resetClusterDebug("c1"), ["DELETE", "/api/admin/clusters/c1/debug", undefined]],
    ["debug test", () => testClusterDebug("c1"), ["POST", "/api/admin/clusters/c1/debug/test", {}]],
    ["debug test in a namespace", () => testClusterDebug("c1", "ops"), ["POST", "/api/admin/clusters/c1/debug/test", { nodeNamespace: "ops" }]],
    ["pulses history", () => getPulsesHistory("", "1h"), ["GET", "/api/pulses/history?range=1h", undefined]],
    ["pulses history of a namespace", () => getPulsesHistory("web", "24h"), ["GET", "/api/pulses/history?ns=web&range=24h", undefined]],
    ["activity page", () => listActivity({ limit: 5, before: "x" }), ["GET", "/api/auth/activity?limit=5&before=x", undefined]],
    ["all activity", () => listActivity(), ["GET", "/api/auth/activity", undefined]],
  ])("%s", async (_name, call, want) => {
    const sent = record();
    await call();
    expect(sent).toEqual([want]);
  });

  it("sends Helm value options and a signal only when given", async () => {
    const sent = record();
    await getHelmValues("ns", "rel", { rev: 3, all: true, signal: new AbortController().signal });
    await getHelmValues("ns", "rel");
    expect(sent.map((s) => s[1])).toEqual([expect.stringContaining("/values?revision=3&all=true"), expect.stringMatching(/\/values\?$/)]);
  });

  it("sorts namespaces and can name the cluster", async () => {
    const sent = record(200, { namespaces: ["b", "a"] });
    expect(await getNamespaces({ cluster: "c 2", background: true, signal: new AbortController().signal })).toEqual(["a", "b"]);
    expect(sent[0]![1]).toBe("/api/namespaces?cluster=c%202");
  });
});

describe("session loss during factor changes", () => {
  it.each([
    ["remove", () => removeTotp()],
    ["replace", () => finishTotpChange("p", "123456", true)],
  ])("%s reports the lost session and still fails", async (_name, call) => {
    const lost = vi.fn();
    setSessionLostHandler(lost);
    record(401, { error: { code: "unauthenticated" } });
    await expect(call()).rejects.toMatchObject({ code: "unauthenticated" });
    expect(lost).toHaveBeenCalledWith("unauthenticated");
  });
});

describe("cancelled and shared reads", () => {
  it("rejects a read that is already cancelled, or that fails while reading the body", async () => {
    const sent = record();
    const gone = new AbortController();
    gone.abort();
    await expect(getNamespaces({ signal: gone.signal })).rejects.toMatchObject({ code: "aborted" });
    expect(sent).toEqual([]);

    vi.stubGlobal("fetch", async () => ({ ok: true, status: 200, headers: new Headers(), text: () => Promise.reject(new Error("reset")) }));
    await expect(getNamespaces()).rejects.toMatchObject({ code: "network" });

    const mid = new AbortController();
    vi.stubGlobal("fetch", async () => ({
      ok: true,
      status: 200,
      headers: new Headers(),
      text: () => {
        mid.abort();
        return Promise.reject(new Error("cut"));
      },
    }));
    await expect(getObjectWith(mid.signal)).rejects.toMatchObject({ code: "aborted" });
  });

  it("sends nothing for a write whose caller has already given up", async () => {
    const sent = record();
    const gone = new AbortController();
    gone.abort();
    await expect(request("/api/x", { method: "POST", signal: gone.signal })).rejects.toMatchObject({ code: "aborted" });
    expect(sent).toEqual([]);
  });

  it("cancels a shared read whose caller gave up while it was being sent", async () => {
    const caller = new AbortController();
    let sent: AbortSignal | undefined;
    vi.stubGlobal("fetch", (_url: string, init: RequestInit) => {
      sent = init.signal!;
      caller.abort();
      return new Promise(() => {});
    });
    await expect(getNamespaces({ signal: caller.signal })).rejects.toMatchObject({ code: "aborted" });
    expect(sent!.aborted).toBe(true);
  });

  it("keeps a shared read going for the others when one waiter cancels, and fails them all together", async () => {
    let fail!: (e: unknown) => void;
    let calls = 0;
    vi.stubGlobal("fetch", () => {
      calls++;
      return new Promise((_, rej) => (fail = rej));
    });
    const quit = new AbortController();
    const first = getNamespaces();
    const second = getNamespaces({ signal: quit.signal });
    const third = getNamespaces({ signal: new AbortController().signal });
    quit.abort();
    await expect(second).rejects.toMatchObject({ code: "aborted" });
    fail(new TypeError("offline"));
    await expect(first).rejects.toMatchObject({ code: "network" });
    await expect(third).rejects.toMatchObject({ code: "network" });
    expect(calls).toBe(1);
  });
});

/** A read that is not shared (it writes its own headers), so its own signal reaches fetch. */
const getObjectWith = (signal: AbortSignal) => getHelmValues("ns", "rel", { signal });

describe("impersonation refusals", () => {
  const refusal = (error: unknown) => new ApiError(403, "impersonation_not_allowed", "no", undefined, { error });

  it("reads group, namespace and role, or nothing when one is missing", () => {
    expect(impersonationForbiddenOf(refusal({ group: "g", namespace: "n", role: "r" }))).toEqual({ group: "g", namespace: "n", role: "r" });
    expect(errorText(refusal({ group: "g", namespace: "n", role: "r" }))).toBe("k9w is not allowed to act as g on this cluster.");
    expect(impersonationForbiddenOf(refusal({ group: 1, namespace: "n", role: "r" }))).toBeUndefined();
    expect(impersonationForbiddenOf(refusal({ group: "g", namespace: 2, role: "r" }))).toBeUndefined();
    expect(impersonationForbiddenOf(refusal({ group: "g", namespace: "n", role: 3 }))).toBeUndefined();
    expect(impersonationForbiddenOf(refusal(undefined))).toBeUndefined();
  });
});

describe("read timeouts and error texts", () => {
  it("calls a body that never finishes a timeout", async () => {
    vi.useFakeTimers();
    try {
      vi.stubGlobal("fetch", async (_: string, init: RequestInit) => ({
        ok: true,
        status: 200,
        headers: new Headers(),
        text: () => new Promise((_res, rej) => init.signal!.addEventListener("abort", () => rej(new Error("aborted")))),
      }));
      const read = expect(getHelmValues("ns", "rel", { signal: new AbortController().signal })).rejects.toMatchObject({ code: "timeout" });
      await vi.advanceTimersByTimeAsync(120_000);
      await read;
    } finally {
      vi.useRealTimers();
    }
  });

  it.each([
    ["busy", "the server is busy checking passwords, try again in"],
    ["invalid_credentials", "invalid username or password"],
    ["apiserver_timeout", "The API server did not answer in time."],
    ["apiserver_unavailable", "The API server is unreachable."],
  ])("words %s for a person", (code, text) => {
    expect(errorText(new ApiError(503, code, "raw", 5))).toContain(text);
  });
});

describe("client options and refusals of rarely used endpoints", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.useRealTimers();
    setSessionLostHandler(undefined as never);
  });

  it("uses the cached access check unless a refresh is asked for", async () => {
    const urls: string[] = [];
    vi.stubGlobal("fetch", async (u: string) => (urls.push(u), new Response("{}")));
    await checkClusterAccess("c1");
    expect(urls).toEqual(["/api/admin/clusters/c1/access/check"]);
  });

  it("reports a lost session when the authenticator change is refused", async () => {
    const lost: string[] = [];
    setSessionLostHandler((c) => lost.push(c));
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ error: { code: "password_change_required" } }), { status: 401 }));
    await expect(finishTotpChange("p", "123456", true)).rejects.toMatchObject({ code: "password_change_required" });
    expect(lost).toContain("password_change_required");
    lost.length = 0;
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ error: { code: "bad_code" } }), { status: 400 }));
    await expect(finishTotpChange("p", "000000", true)).rejects.toMatchObject({ code: "bad_code" });
    expect(lost).toEqual([]);
  });

  it("gives up after the caller's own timeout", async () => {
    vi.useFakeTimers();
    vi.stubGlobal("fetch", (_u: string, init: RequestInit) => new Promise((_r, reject) => init.signal!.addEventListener("abort", () => reject(new DOMException("x", "AbortError")))));
    const p = expect(request("/api/slow", { timeoutMs: 50 })).rejects.toMatchObject({ code: "timeout" });
    await vi.advanceTimersByTimeAsync(60);
    await p;
  });
});
