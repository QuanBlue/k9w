import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, deleteObject, enrollConfirm, errorText, keepRecentFailures, recentFailuresText, takeRecentFailures, waitText, getMe, getObjectJson, lastRequestAt, setCsrfToken, setSessionLostHandler, setSessionRotatedHandler, stepUp, logout } from "./api";

type Call = { path: string; token?: string; body?: unknown };

/** A server with one session; rotate() replaces it, as a step-up does. */
function fakeServer() {
  const s = {
    token: "t1",
    username: "alice",
    calls: [] as Call[],
    rotate() {
      s.token += "+";
    },
  };
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    const token = (init.headers as Record<string, string>)["X-CSRF-Token"];
    s.calls.push({ path, token, body: init.body ? JSON.parse(init.body as string) : undefined });
    const json = (status: number, o: unknown) => new Response(JSON.stringify(o), { status });
    if (path === "/api/me") return json(200, { username: s.username, csrfToken: s.token });
    if (init.method !== "GET" && token !== s.token && path !== "/api/auth/totp/enroll") return json(403, { error: { code: "csrf_failed" } });
    if (path === "/api/auth/stepup") s.rotate();
    return json(200, {});
  });
  return s;
}

describe("API client and replaced sessions", () => {
  let lost: string[];
  beforeEach(() => {
    lost = [];
    setSessionLostHandler((c) => lost.push(c));
  });
  afterEach(() => {
    setCsrfToken("");
    setSessionLostHandler(undefined);
    setSessionRotatedHandler(undefined);
    vi.unstubAllGlobals();
  });

  it("step-up refetches the CSRF token before the socket is replaced", async () => {
    const s = fakeServer();
    await getMe();
    const seen: string[] = [];
    setSessionRotatedHandler(() => seen.push(s.calls.at(-1)!.path));
    const stepping = stepUp("123456");
    const write = deleteObject("x"); // waits for the new session
    await Promise.all([stepping, write]);
    expect(seen).toEqual(["/api/me"]);
    expect(s.calls.map((c) => [c.path, c.token])).toEqual([
      ["/api/me", undefined],
      ["/api/auth/stepup", "t1"],
      ["/api/me", undefined],
      ["/api/object/x", "t1+"],
    ]);
  });

  it("repeats a request once when another tab replaced the session", async () => {
    const s = fakeServer();
    await getMe();
    s.rotate();
    await deleteObject("x");
    expect(s.calls.at(-1)).toMatchObject({ path: "/api/object/x", token: "t1+" });
    expect(lost).toEqual([]);
  });

  it("does not repeat a request as another account", async () => {
    const s = fakeServer();
    await getMe();
    s.rotate();
    s.username = "bob";
    await expect(deleteObject("x")).rejects.toMatchObject({ code: "csrf_failed" });
    expect(s.calls.filter((c) => c.path === "/api/object/x")).toHaveLength(1);
  });

  it("asks /api/me once when the session is gone, not again to refresh it", async () => {
    const s = fakeServer();
    await getMe();
    vi.stubGlobal("fetch", async (path: string) => {
      s.calls.push({ path });
      return new Response(JSON.stringify({ error: { code: "unauthenticated" } }), { status: 401 });
    });
    const before = s.calls.length;
    await expect(getMe()).rejects.toMatchObject({ code: "unauthenticated" });
    expect(s.calls.slice(before).map((c) => c.path)).toEqual(["/api/me"]);
  });

  it("sends the enrollment password only when given", async () => {
    const s = fakeServer();
    await enrollConfirm("123456");
    await enrollConfirm("123456", "fake-password");
    expect(s.calls.map((c) => c.body)).toEqual([{ code: "123456" }, { code: "123456", password: "fake-password" }]);
  });

  /** The server ends the session before it answers a logout: the socket and other calls see the
   * loss while the logout is on its way. */
  function slowLogout(status: number) {
    let answer!: () => void;
    const answered = new Promise<void>((r) => (answer = r));
    vi.stubGlobal("fetch", async (path: string) => {
      if (path === "/api/auth/logout") {
        await answered;
        return new Response(JSON.stringify(status === 200 ? {} : { error: { code: "internal" } }), { status });
      }
      return new Response(JSON.stringify({ error: { code: "unauthenticated" } }), { status: 401 });
    });
    return answer;
  }

  it("a logout keeps the session loss it causes from showing a sign-in form before it is answered", async () => {
    const answer = slowLogout(200);
    const out = logout();
    await expect(deleteObject("x")).rejects.toMatchObject({ code: "unauthenticated" });
    expect(lost).toEqual([]);
    answer();
    await out;
    expect(lost).toEqual([]);
  });

  it("a logout that fails reports the loss it held", async () => {
    const answer = slowLogout(500);
    const out = logout();
    await expect(deleteObject("x")).rejects.toMatchObject({ code: "unauthenticated" });
    expect(lost).toEqual([]);
    answer();
    await expect(out).rejects.toBeInstanceOf(ApiError);
    expect(lost).toEqual(["unauthenticated"]);
  });
});

describe("background requests", () => {
  afterEach(() => {
    setCsrfToken("");
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("are marked, retries included, and do not count as activity", async () => {
    const sent: (string | undefined)[] = [];
    let status = 200;
    vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
      sent.push((init.headers as Record<string, string>)["X-K9w-Background"]);
      let answer = 200;
      if (path !== "/api/me") [answer, status] = [status, 200];
      const body = answer === 200 ? { username: "alice", csrfToken: "t" } : { error: { code: "unauthenticated" } };
      return new Response(JSON.stringify(body), { status: answer });
    });
    await getMe();
    const before = lastRequestAt();
    vi.spyOn(Date, "now").mockReturnValue(before + 120_000);
    status = 401; // the read, a new token, the read again
    await getObjectJson("x", { background: true });
    await getMe({ background: true });
    expect(sent).toEqual([undefined, "1", "1", "1", "1"]);
    expect(lastRequestAt()).toBe(before);
  });
});

describe("sign-in refusals and failures", () => {
  it("names each refusal and its wait", () => {
    expect(waitText(undefined)).toBe("a few seconds");
    expect(waitText(45)).toBe("45 s");
    expect(waitText(300)).toBe("5 min");
    expect(errorText(new ApiError(429, "rate_limited", "x", 30))).toBe("too many attempts from your address, try again in 30 s");
    expect(errorText(new ApiError(429, "locked", "x", 1800))).toBe(
      "too many failed sign-ins: try again in 30 min, or ask an administrator to unlock the account",
    );
    expect(errorText(new ApiError(503, "busy", "x", 2))).toBe("the server is busy checking passwords, try again in 2 s");
  });

  it("keeps the failures since the last sign-in once", () => {
    expect(takeRecentFailures()).toBeUndefined();
    const answer = { recentFailures: { count: 3, last: "2026-12-03T10:00:00Z" } };
    expect(keepRecentFailures(answer)).toBe(answer);
    keepRecentFailures({});
    const f = takeRecentFailures();
    expect(f?.count).toBe(3);
    expect(takeRecentFailures()).toBeUndefined();
    expect(recentFailuresText(f!)).toMatch(/^3 failed sign-ins on your account since your last sign-in, the last at .+\. If that was not you, change your password\.$/);
    expect(recentFailuresText({ count: 1, last: "bad" })).toBe("1 failed sign-in on your account since your last sign-in. If that was not you, change your password.");
  });
});
