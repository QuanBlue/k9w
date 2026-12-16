import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, deleteObject, enrollConfirm, errorText, httpErrorText, keepRecentFailures, recentFailuresText, takeRecentFailures, waitText, getMe, getObjectJson, lastRequestAt, serverMessage, setCsrfToken, setSessionLostHandler, setSessionRotatedHandler, stepUp, logout } from "./api";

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

  it("a write refused during a step-up waits for it, then repeats with the new token", async () => {
    const s = fakeServer();
    await getMe();
    let release!: () => void;
    const gate = new Promise<void>((r) => (release = r));
    let writeSent!: () => void;
    const sent = new Promise<void>((r) => (writeSent = r));
    const inner = globalThis.fetch;
    vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
      if (path === "/api/object/x" && s.calls.every((c) => c.path !== "/api/object/x")) {
        // the first try left with the old token; the step-up rotates the session before it is answered
        await inner(path, init);
        writeSent();
        await gate;
        return new Response(JSON.stringify({ error: { code: "csrf_failed" } }), { status: 403 });
      }
      if (path === "/api/auth/stepup") {
        await sent;
        const res = await inner(path, init);
        release();
        return res;
      }
      return inner(path, init);
    });
    const write = deleteObject("x");
    const stepping = stepUp("123456");
    await Promise.all([write, stepping]);
    const writes = s.calls.filter((c) => c.path === "/api/object/x");
    expect(writes).toHaveLength(2);
    expect(writes[1]!.token).toBe(s.token);
    expect(lost).toEqual([]);
  });

  it("a step-up refused for its CSRF token refreshes the token and repeats itself", async () => {
    const s = fakeServer();
    await getMe();
    s.rotate(); // another tab replaced the session: the step-up leaves with a stale token
    await stepUp("123456");
    const ups = s.calls.filter((c) => c.path === "/api/auth/stepup");
    expect(ups.map((c) => c.token)).toEqual(["t1", "t1+"]);
    expect(s.token).toBe("t1++");
  });

  it("repeats a refused write after a refresh whose answer has no CSRF token", async () => {
    const calls: { path: string; token?: string }[] = [];
    let first = true;
    vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
      calls.push({ path, token: (init.headers as Record<string, string>)["X-CSRF-Token"] });
      if (path === "/api/me") {
        const body = calls.length === 1 ? { username: "alice", csrfToken: "t1" } : { username: "alice" };
        return new Response(JSON.stringify(body), { status: 200 });
      }
      if (first) {
        first = false;
        return new Response(JSON.stringify({ error: { code: "csrf_failed" } }), { status: 403 });
      }
      return new Response("", { status: 200 }); // an empty body reads as {}
    });
    await getMe();
    await expect(deleteObject("x")).resolves.toEqual({});
    expect(calls).toEqual([
      { path: "/api/me", token: undefined },
      { path: "/api/object/x", token: "t1" },
      { path: "/api/me", token: undefined },
      { path: "/api/object/x", token: undefined },
    ]);
  });

  it("sends the delete propagation, the new user's access, and reads a missing resource list as empty", async () => {
    const bodies: Record<string, unknown>[] = [];
    vi.stubGlobal("fetch", async (_path: string, init: RequestInit) => {
      bodies.push(init.body ? JSON.parse(init.body as string) : undefined);
      return new Response("{}", { status: 200 });
    });
    const api = await import("./api");
    await deleteObject("x", false, undefined, "Orphan");
    await deleteObject("x", false, undefined, "Background");
    const access = { cluster: "prod", role: "viewer" as const, namespaces: ["dev"] };
    await api.createUser("bob", [], access);
    expect(bodies).toEqual([{ propagationPolicy: "Orphan" }, {}, { username: "bob", groups: [], access }]);
    expect(await api.getResources()).toEqual([]);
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

  it("covers session loss holding, restore running, cluster gone, parseRetryAfter, role predicates, and REST wrappers", async () => {
    const api = await import("./api");

    // parseRetryAfter: null, seconds, HTTP date future/past, invalid
    expect(api.parseRetryAfter(null, 1000)).toBeUndefined();
    expect(api.parseRetryAfter("30", 1000)).toBe(30);
    expect(api.parseRetryAfter("0", 1000)).toBe(0);
    const future = new Date(10_000).toUTCString();
    expect(api.parseRetryAfter(future, 5_000)).toBe(5);
    expect(api.parseRetryAfter(new Date(1_000).toUTCString(), 5_000)).toBe(0);
    expect(api.parseRetryAfter("not-a-date", 1000)).toBeUndefined();

    // holdSessionLoss, sessionLossHeld, reportSessionLost
    const lost = vi.fn();
    api.setSessionLostHandler(lost);
    expect(api.sessionLossHeld()).toBe(false);
    const rel = api.holdSessionLoss();
    expect(api.sessionLossHeld()).toBe(true);
    api.reportSessionLost("unauthenticated");
    expect(lost).not.toHaveBeenCalled();
    rel();
    rel(); // idempotent
    expect(api.sessionLossHeld()).toBe(false);
    expect(lost).toHaveBeenCalledWith("unauthenticated");
    api.reportSessionLost("totp_required");
    expect(lost).toHaveBeenCalledWith("totp_required");
    api.setSessionLostHandler(undefined);

    // reportClusterGone
    const gone = vi.fn();
    api.setClusterGoneHandler(gone);
    api.reportClusterGone("prod");
    api.reportClusterGone();
    expect(gone).toHaveBeenCalledWith("prod");
    api.setClusterGoneHandler(undefined);

    // isSuperAdmin, isClusterAdmin, isAdmin
    const baseMe = { username: "u", groups: [] as string[], features: { readOnly: false, exec: true, secretReveal: true, portForward: true }, csrfToken: "" };
    expect(api.isSuperAdmin({ ...baseMe, mode: "local", superAdmin: true })).toBe(true);
    expect(api.isSuperAdmin({ ...baseMe, mode: "local", groups: [api.ADMIN_GROUP] })).toBe(true);
    expect(api.isClusterAdmin({ ...baseMe, mode: "local", adminClusters: ["c1"] })).toBe(true);
    expect(api.isAdmin({ ...baseMe, mode: "local", adminClusters: ["c1"] })).toBe(true);
    expect(api.isAdmin({ ...baseMe, mode: "dev" })).toBe(false);
    expect(api.adminDenied({ ...baseMe, mode: "local" })).toContain("k9w:super-admin");

    // POST with form: true leaves Content-Type unset for FormData boundaries
    let formHeaders: Record<string, string> | undefined;
    vi.stubGlobal("fetch", async (_url: string, init?: RequestInit) => {
      formHeaders = init?.headers as Record<string, string>;
      return new Response(JSON.stringify({ ok: true }), { status: 200 });
    });
    await api.request("/api/upload", { method: "POST", form: new FormData() });
    expect(formHeaders?.["Content-Type"]).toBeUndefined();

    // 503 restore_in_progress + setStatePauseHandler
    const onRestore = vi.fn();
    api.setStatePauseHandler(onRestore);
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ error: { code: "restore_in_progress", message: "restoring" } }), { status: 503 }));
    await expect(api.request("/api/foo")).rejects.toThrow("restoring");
    expect(onRestore).toHaveBeenCalledExactlyOnceWith("restore_in_progress");
    api.setStatePauseHandler(undefined);

    // Exercise all REST wrappers against a recording fetch
    const calls: { url: string; method: string; body?: string }[] = [];
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      calls.push({ url: String(url), method: init?.method ?? "GET", body: typeof init?.body === "string" ? init.body : undefined });
      if (String(url).includes("/rbac.yaml")) return new Response("apiVersion: rbac.authorization.k8s.io/v1", { status: 200 });
      return new Response(JSON.stringify({ items: [], namespaces: ["default"], resources: [], users: [], groups: [], clusters: [], sessions: [], ok: true }), { status: 200 });
    });

    api.setCsrfToken("tok");
    expect(api.featuresFor("default")).toBeUndefined();
    await api.getMe();
    expect(api.featuresFor("default")).toBeUndefined();
    await api.getSession();
    await api.getNamespaces();
    await api.getResources();

    const gvr = { group: "apps", version: "v1", resource: "deployments" };
    const core = { group: "", version: "v1", resource: "pods" };
    expect(api.objectPath(gvr, "dev", "web")).toBe("apps/v1/deployments/dev/web");
    expect(api.objectPath(core, "_", "n1")).toBe("_/v1/pods/_/n1");
    await api.getObjectYaml("v1/pods/dev/p1");
    await api.getObjectJson("v1/pods/dev/p1", { background: true });
    await api.getDescribe("v1/pods/dev/p1");
    await api.getXRay(gvr, "dev", "web", { background: true });
    await api.getXRay(core, "dev", undefined);
    await api.objectAction("restart", "apps/v1/deployments/dev/web");
    await api.revealSecret("v1/secrets/dev/s1");
    await api.revealSecretJson("v1/secrets/dev/s1");
    await api.applyYaml("v1/pods/dev/p1", "kind: Pod", true);
    await api.deleteObject("v1/pods/dev/p1", true, undefined, "Foreground");
    await api.scaleObject("apps/v1/deployments/dev/web", 3);
    await api.restartObject("apps/v1/deployments/dev/web");

    await api.getHelmHistory("dev", "app");
    await api.getHelmManifest("dev", "app", 2);
    await api.getHelmManifest("dev", "app");
    await api.getHelmNotes("dev", "app", 2);
    await api.getHelmNotes("dev", "app");
    await api.getHelmValues("dev", "app", { rev: 2, all: true });
    await api.getHelmValues("dev", "app");
    await api.rollbackHelm("dev", "app", 1);
    await api.uninstallHelm("dev", "app");

    await api.createPortForward({ namespace: "dev", pod: "p1", port: 8080 });
    await api.listPortForwards({ background: true });
    await api.stopPortForward("pf-1");

    await api.getCanIRules("dev", "alice");
    await api.getCanIRules("dev");
    await api.getCanI({ namespace: "dev", verb: "get", group: "", resource: "pods", name: "p1", user: "alice" });
    await api.getCanI({ namespace: "dev", verb: "list", group: "apps", resource: "deployments" });

    await api.getAuthMethods();
    await api.login("u", "p");
    await api.enrollLinkInfo("tok");
    await api.redeemEnrollLink("tok", "pw");
    await api.listSessions();
    await api.endSession("s1");
    await api.getTelegramPairing();
    await api.createTelegramPairCode();
    await api.cancelTelegramPairCode();
    await api.confirmTelegramPairing(700);
    await api.confirmMattermostPairing("mm-user-1");
    await api.unpairTelegram();
    await api.unpairMattermost();
    await api.redeemTelegramSecret("tok");
    await api.listTelegramPairings();
    await api.adminUnpairTelegram("bob");
    await api.choosePassword("old", "new");
    await api.verifyTotp("123456");
    await api.verifyRecovery("REC-1");
    await api.enrollStart();
    await api.enrollConfirm("123456", "pw");
    await api.logout();
    await api.logoutAll();

    await api.signInStatus();
    await api.listUsers();
    await api.createUser("bob", ["devs"]);
    await api.patchUser("bob", { disabled: true });
    await api.deleteUser("bob");
    await api.userOp("bob", "unlock");
    await api.listGroups();
    await api.createGroup("ops", "view", ["dev"]);
    await api.deleteGroup("ops");
    await api.groupMembers("ops", { add: ["bob"] });
    await api.listAudit({ user: "bob" });
    await api.auditActions();

    await api.getSettings();
    await api.putSettings({ a: "1" });
    await api.getBackupSettings();
    await api.putBackupSettings({ b: "2" });
    await api.testBackupSettings({ b: "2" });
    await api.confirmSettings();
    await api.changePassword("old", "new");

    await api.listClusters();
    await api.listAdminClusters();
    await api.addCluster({ id: "c2", name: "C2", mode: "shared" } as any);
    await api.updateCluster("c2", { name: "C2b" } as any);
    await api.putClusterAccess("c2", []);
    await api.markRbacApplied("c2");
    await api.deleteCluster("c2");
    await api.testNewCluster({ name: "C2" } as any);
    await api.testStoredCluster("c2");

    // getClusterRbacYaml (with and without id, plus HTTP error and network error)
    expect(await api.getClusterRbacYaml("c2")).toContain("rbac");
    expect(await api.getClusterRbacYaml()).toContain("rbac");
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ error: { code: "err", message: "no rbac" } }), { status: 404 }));
    await expect(api.getClusterRbacYaml("c2")).rejects.toThrow("HTTP 404");
    vi.stubGlobal("fetch", async () => { throw new TypeError("offline"); });
    await expect(api.getClusterRbacYaml("c2")).rejects.toThrow("server unreachable");

    // refreshSession failure during 401 retry + /api/me retry while rotating is in flight
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ username: "alice", csrfToken: "tok" }), { status: 200 }));
    await api.getMe();

    vi.stubGlobal("fetch", async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.endsWith("/api/fail-me")) return new Response(JSON.stringify({ error: { code: "unauthenticated", message: "nope" } }), { status: 401 });
      if (url.endsWith("/api/me")) return new Response(JSON.stringify({ error: { code: "unauthenticated", message: "gone" } }), { status: 401 });
      return new Response("{}", { status: 200 });
    });
    await expect(api.request("/api/fail-me")).rejects.toThrow("nope");

    let releaseRot!: () => void;
    const rotGate = new Promise<void>((r) => { releaseRot = r; });
    let meResolveFirst!: () => void;
    const meHold = new Promise<void>((r) => { meResolveFirst = r; });
    let step = 0;
    vi.stubGlobal("fetch", async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/api/auth/stepup")) {
        meResolveFirst();
        await rotGate;
        return new Response(JSON.stringify({ csrfToken: "new-tok" }), { status: 200 });
      }
      if (url.endsWith("/api/me")) {
        step++;
        if (step === 1) {
          await meHold;
          return new Response(JSON.stringify({ error: { code: "unauthenticated", message: "rotated" } }), { status: 401 });
        }
        return new Response(JSON.stringify({ username: "alice", csrfToken: "new-tok" }), { status: 200 });
      }
      return new Response("{}", { status: 200 });
    });
    const meP = api.request<{ username: string }>("/api/me");
    const rotP = api.stepUp("pw");
    releaseRot();
    await rotP;
    expect((await meP).username).toBe("alice");

    expect(calls.length).toBeGreaterThan(50);
    vi.unstubAllGlobals();
    api.setCsrfToken("");
  });
});

describe("errors without a k9w error body", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("names a proxy that cannot reach k9w for 502/503/504, and keeps every other status", async () => {
    expect(httpErrorText(502)).toBe("k9w server not reachable through the proxy (HTTP 502)");
    expect(httpErrorText(504, "Gateway Timeout")).toBe("k9w server not reachable through the proxy (HTTP 504)");
    expect(httpErrorText(503, "Service Unavailable", true)).toBe("Service Unavailable");
    expect(httpErrorText(500)).toBe("HTTP 500");
    expect(httpErrorText(404, "Not Found")).toBe("Not Found");

    let answer = () => new Response("", { status: 502 });
    vi.stubGlobal("fetch", async () => answer());
    await expect(getObjectJson("x")).rejects.toThrow("k9w server not reachable through the proxy (HTTP 502)");
    answer = () => new Response("<html>Bad Gateway</html>", { status: 503, statusText: "Service Unavailable" });
    await expect(getObjectJson("x")).rejects.toThrow("k9w server not reachable through the proxy (HTTP 503)");
    // k9w's own JSON error keeps its message, or its status text when it has none.
    answer = () => new Response(JSON.stringify({ error: { code: "unavailable", message: "cannot read the store" } }), { status: 503 });
    await expect(getObjectJson("x")).rejects.toThrow("cannot read the store");
    answer = () => new Response(JSON.stringify({ error: { code: "restore_in_progress" } }), { status: 503, statusText: "Service Unavailable" });
    await expect(getObjectJson("x")).rejects.toThrow("Service Unavailable");
    answer = () => new Response("", { status: 500 });
    await expect(getObjectJson("x")).rejects.toThrow("HTTP 500");
  });
});

describe("serverMessage", () => {
  it("returns only the text the server wrote, never the filled-in status", () => {
    expect(serverMessage(new ApiError(409, "proposal_stale", "changed", undefined, { error: { code: "proposal_stale", message: "changed" } }))).toBe("changed");
    expect(serverMessage(new ApiError(409, "proposal_stale", "HTTP 409", undefined, { error: { code: "proposal_stale", message: "" } }))).toBe("");
    expect(serverMessage(new ApiError(409, "proposal_stale", "HTTP 409", undefined, { error: { code: "proposal_stale" } }))).toBe("");
    expect(serverMessage(new ApiError(409, "409", "Conflict", undefined, { message: "top-level" }))).toBe("");
    expect(serverMessage(new ApiError(409, "409", "Conflict"))).toBe("");
    expect(serverMessage(new ApiError(409, "x", "m", undefined, { error: { message: 7 } }))).toBe("");
  });
});

describe("featuresOf", () => {
  it("follows the newest /api/me answer of the cluster, for the command bar, the help and the guide alike", async () => {
    const { featuresOf, getClusterSizing, putClusterSizing, getClusterAI, putClusterAI } = await import("./api");
    const old = { readOnly: true, exec: false, secretReveal: false, portForward: false } as const;
    const me = { username: "a", groups: [], features: old, csrfToken: "t", clusterId: "c9" } as never;
    expect(featuresOf(me).rightsizing).toBeUndefined();
    const fresh = { ...old, rightsizing: true };
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ ...(me as object), features: fresh }), { status: 200 }));
    await getMe({ cluster: "c9" });
    expect(featuresOf(me).rightsizing).toBe(true);
    await getClusterSizing("prod");
    await putClusterSizing("prod", true);
    await getClusterAI("prod");
    await putClusterAI("prod", { mode: "off" });
    vi.unstubAllGlobals();
  });
});
