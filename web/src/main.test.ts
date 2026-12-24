// Mounts the real app root: session lifecycle, reconnect gate, restore polling, auth screens, and returnTo.
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render as renderNode, textOf, type Node } from "./test/renderer";
import type { WsClient } from "./ws/client";

const h = vi.hoisted(() => ({
  root: null as Node | null,
  dispose: null as (() => void) | null,
  ws: undefined as any,
  activity: undefined as (() => void) | undefined,
  dispatch: undefined as ((ev: any) => void) | undefined,
  clusterProps: undefined as any,
  signOut: undefined as (() => void) | undefined,
  onRetry: undefined as (() => void) | undefined,
}));

vi.mock("solid-js/web", async () => {
  const r = await import("./test/renderer");
  return {
    render: (code: () => any) => {
      h.root = r.createNode("root");
      h.dispose = r.render(code, h.root);
      return h.dispose;
    },
  };
});
vi.mock("./theme", () => ({}));
vi.mock("./ClusterHost", () => ({
  ClusterHost: (props: any) => {
    h.clusterProps = props;
    void props.router;
    void props.ws;
    void props.me;
    void props.missing;
    const el = createNode("div");
    el.props.class = "mock-host";
    return el;
  },
}));
vi.mock("./auth/LinkScreen", () => ({
  default: (props: any) => {
    h.dispatch = props.dispatch;
    void props.token;
    return createNode("div");
  },
}));
vi.mock("./auth/TgSecretScreen", () => ({
  default: (props: any) => {
    h.onRetry = props.onDone;
    void props.token;
    const el = createNode("div");
    el.props["data-screen"] = "tgSecret";
    return el;
  },
}));
vi.mock("./auth/AuthScreens", () => {
  const screen = (name: string) => (props: any) => {
    if (props.dispatch) h.dispatch = props.dispatch;
    if (props.onRetry) h.onRetry = props.onRetry;
    if (props.onSignOut) h.signOut = props.onSignOut;
    void props.notice;
    void props.user;
    void props.methods;
    void props.codes;
    void props.message;
    const el = createNode("div");
    el.props["data-screen"] = name;
    return el;
  };
  return {
    ChangePasswordScreen: screen("changePw"),
    DeniedScreen: screen("denied"),
    EnrollScreen: screen("enroll"),
    ErrorScreen: screen("error"),
    LoginScreen: screen("login"),
    RecoveryScreen: screen("recovery"),
    StepUpDialog: screen("stepup"),
    TotpScreen: screen("totp"),
  };
});
vi.mock("./auth/keepalive", () => ({
  createKeepAlive: (o: { ping: () => Promise<unknown> }) => () => void o.ping(),
  installKeepAlive: (f: () => void) => ((h.activity = f), () => {}),
}));
vi.mock("./ws/client", () => ({
  wsURL: () => "ws://localhost/ws",
  WsClient: class {
    stop = vi.fn();
    rebind = vi.fn();
    retryNow = vi.fn();
    sessionReplaced = vi.fn();
    gate?: () => Promise<string>;
    constructor() {
      h.ws = this;
    }
  },
}));

function jsonRes(body: unknown, status = 200): Response {
  const s = JSON.stringify(body);
  return { ok: status >= 200 && status < 300, status, statusText: "", headers: new Headers(), text: async () => s, json: async () => body } as any;
}

function stubBrowser(opts: { hash?: string; pathname?: string; search?: string } = {}) {
  const winListeners = new Map<string, Set<(...a: any[]) => void>>();
  const docListeners = new Map<string, Set<(...a: any[]) => void>>();
  const storage = new Map<string, string>();
  const local = new Map<string, string>();
  const loc = {
    protocol: "https:",
    host: "localhost",
    origin: "https://localhost",
    pathname: opts.pathname ?? "/",
    search: opts.search ?? "",
    hash: opts.hash ?? "",
    reload: vi.fn(),
  };
  const hist = {
    state: null as any,
    replaceState: vi.fn((s: any, _t: string, url?: string) => {
      hist.state = s;
      if (url) {
        const [p, q] = url.split("?");
        loc.pathname = p ?? "/";
        loc.search = q ? `?${q}` : "";
      }
    }),
    pushState: vi.fn(),
  };
  const bcMessages: ((e: any) => void)[] = [];
  const bcPost = vi.fn();
  vi.stubGlobal(
    "BroadcastChannel",
    class {
      addEventListener(_t: string, f: (e: any) => void) {
        bcMessages.push(f);
      }
      postMessage = bcPost;
    },
  );
  // The session notices place themselves in the frame (insideFrame) on the next frame.
  vi.stubGlobal("requestAnimationFrame", vi.fn(() => 1));
  vi.stubGlobal("sessionStorage", {
    getItem: (k: string) => storage.get(k) ?? null,
    setItem: (k: string, v: string) => storage.set(k, v),
    removeItem: (k: string) => storage.delete(k),
  });
  vi.stubGlobal("localStorage", {
    getItem: (k: string) => local.get(k) ?? null,
    setItem: (k: string, v: string) => local.set(k, v),
    removeItem: (k: string) => local.delete(k),
  });
  vi.stubGlobal("window", {
    history: hist,
    location: loc,
    addEventListener: (t: string, f: any) => {
      if (!winListeners.has(t)) winListeners.set(t, new Set());
      winListeners.get(t)!.add(f);
    },
    removeEventListener: (t: string, f: any) => winListeners.get(t)?.delete(f),
  });
  vi.stubGlobal("document", {
    getElementById: () => createNode("div"),
    querySelector: () => null,
    addEventListener: (t: string, f: any) => {
      if (!docListeners.has(t)) docListeners.set(t, new Set());
      docListeners.get(t)!.add(f);
    },
    removeEventListener: (t: string, f: any) => docListeners.get(t)?.delete(f),
  });
  return { winListeners, docListeners, loc, hist, bcMessages, bcPost, storage };
}

// The first test imports main, which renders on import: the cold transform of its module graph
// (solid-js, api, router, prefs, the auth state) used to count against that test's 5 s budget, and
// on a busy machine it ran out. The import then finished after the test had been torn down, so its
// Root was never disposed and answered for the next tests too (a second expiry check, a stolen
// dispatch). The graph is loaded here, under the hook's own timeout; these modules only define
// signals and functions when imported, and main's own side effects still run inside the test.
beforeAll(async () => {
  await Promise.all([
    import("solid-js"),
    import("./api"),
    import("./router"),
    import("./prefs"),
    import("./userState"),
    import("./auth/machine"),
    import("./auth/stepup"),
    import("./auth/sessionEnd"),
    import("./auth/returnTo"),
    import("./auth/enrollLink"),
    import("./components/ChunkFailed"),
    // Node loads its fetch internals on the first Response: not part of the test either.
    new Response("{}").json(),
  ]);
}, 120_000);

afterEach(() => {
  h.dispose?.();
  h.dispose = null;
  h.root = null;
  h.activity = undefined;
  h.dispatch = undefined;
  h.clusterProps = undefined;
  h.onRetry = undefined;
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("main root", () => {
  it("marks the reconnect check as background, and the keep-alive not", async () => {
    const marks: (string | undefined)[] = [];
    const env = stubBrowser();
    vi.stubGlobal("fetch", async (path: string, init?: RequestInit) => {
      if (String(path).endsWith("/api/session")) return new Response(JSON.stringify({ authenticated: true }));
      // The account's preferences, read after sign-in (prefs.ts), are not session checks.
      if (String(path).endsWith("/api/me/prefs")) return new Response(JSON.stringify({ prefs: {}, saved: true }));
      marks.push((init?.headers as Record<string, string>)?.["X-K9w-Background"]);
      return new Response(JSON.stringify({ username: "alice", csrfToken: "t", mode: "local" }));
    });
    await import("./main");
    await vi.waitFor(() => expect(h.activity).toBeDefined());
    await (h.ws as WsClient).gate!();
    h.activity!();
    await vi.waitFor(() => expect(marks).toHaveLength(3));
    expect(marks).toEqual([undefined, "1", undefined]);

    // Window & BroadcastChannel events
    env.loc.hash = "#enroll=abc";
    env.winListeners.get("hashchange")?.forEach((f) => f());
    expect(env.loc.reload).toHaveBeenCalledTimes(1);
    env.loc.hash = "#tgsecret=sec-abc";
    env.winListeners.get("hashchange")?.forEach((f) => f());
    expect(env.loc.reload).toHaveBeenCalledTimes(2);
    env.winListeners.get("popstate")?.forEach((f) => f({ state: null }));
    env.winListeners.get("online")?.forEach((f) => f());
    expect(h.ws.retryNow).toHaveBeenCalledTimes(1);
    env.bcMessages.forEach((f) => f({ data: "rotated" }));
    expect(h.ws.sessionReplaced).toHaveBeenCalledTimes(1);

    // Session rotation handler (lines 50-51)
    const api = await import("./api");
    await api.rotateSession("/api/auth/stepup", { code: "123456" });
    expect(env.bcPost).toHaveBeenCalledWith("rotated");
  });

  it("handles session probe 401, unknown_cluster fallback, error/denied screens, checkSession verdicts, and all auth screens", async () => {
    const env = stubBrowser({ pathname: "/ns/shop/pods" });
    let sessionResp: () => Response = () => new Response(JSON.stringify({ authenticated: false, code: "unauthenticated" }));
    let meResp: (init?: RequestInit) => Response = () => new Response(JSON.stringify({ username: "alice", csrfToken: "t", mode: "local" }));

    vi.stubGlobal("fetch", async (path: string, init?: RequestInit) => {
      if (String(path).endsWith("/api/session")) return sessionResp();
      if (String(path).endsWith("/api/auth/logout")) return new Response("{}", { status: 500 });
      return meResp(init);
    });

    const { Root } = await import("./main");
    h.root = createNode("root");
    h.dispose = renderNode(() => createComponent(Root as any, {}) as any, h.root);
    // 1) Initial probe returned unauthenticated -> LoginScreen (and rememberReturnTo saved /ns/shop/pods)
    await vi.waitFor(() => expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "login")).toBe(true));
    expect(await h.ws.gate()).toBe("stop"); // not in app

    // Drive all auth screen transitions via dispatch
    h.dispatch!({ e: "login", next: "totp", user: "alice", methods: { password: true, totp: true } });
    expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "totp")).toBe(true);
    h.dispatch!({ e: "login", next: "change_password", user: "alice" });
    expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "changePw")).toBe(true);
    h.dispatch!({ e: "me401", code: "enroll_required" });
    expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "enroll")).toBe(true);
    h.dispatch!({ e: "enrolled", codes: ["A-1"] });
    expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "recovery")).toBe(true);

    // 2) Retry -> loadMe hits 403 forbidden -> DeniedScreen
    sessionResp = () => new Response(JSON.stringify({ authenticated: true }));
    meResp = () => new Response(JSON.stringify({ error: { code: "forbidden", message: "blocked" } }), { status: 403 });
    h.dispatch!({ e: "codesSaved" });
    await vi.waitFor(() => expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "denied")).toBe(true));

    // 3) Retry -> loadMe hits 500 -> ErrorScreen
    meResp = () => new Response(JSON.stringify({ error: { code: "err", message: "down" } }), { status: 500 });
    h.onRetry!();
    await vi.waitFor(() => expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "error")).toBe(true));

    // 4) Retry -> loadMe hits 404 unknown_cluster -> fallback fails first (line 91), then succeeds!
    meResp = () => new Response(JSON.stringify({ error: { code: "unknown_cluster", message: "gone" } }), { status: 404 });
    h.onRetry!();
    await vi.waitFor(() => expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "error")).toBe(true));

    let meCalls = 0;
    meResp = () => {
      meCalls++;
      if (meCalls === 1) return new Response(JSON.stringify({ error: { code: "unknown_cluster", message: "gone" } }), { status: 404 });
      return new Response(JSON.stringify({ username: "alice", csrfToken: "t", mode: "local" }));
    };
    // Change location so returnTo differs and triggers replaceState + router.sync on entering app
    env.loc.pathname = "/";
    h.onRetry!();
    await vi.waitFor(() => expect(h.clusterProps).toBeDefined());
    expect(env.hist.replaceState).toHaveBeenCalled();

    // 5) checkSession verdicts: 500 -> retry, 404 unknown_cluster -> stop, 403 forbidden -> denied
    meResp = () => new Response("{}", { status: 500 });
    expect(await h.ws.gate()).toBe("retry");
    meResp = () => new Response(JSON.stringify({ error: { code: "unknown_cluster", message: "gone" } }), { status: 404 });
    expect(await h.ws.gate()).toBe("stop");
    meResp = () => new Response(JSON.stringify({ error: { code: "forbidden", message: "" } }), { status: 403 });
    expect(await h.ws.gate()).toBe("stop");
    await vi.waitFor(() => expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "denied")).toBe(true));

    // 6) Re-enter app, test ClusterHost onDenied and onLoggedOut, plus 401 during holdSessionLoss vs normal
    h.clusterProps = undefined;
    meResp = () => new Response(JSON.stringify({ username: "alice", csrfToken: "t", mode: "local" }));
    h.onRetry!();
    await vi.waitFor(() => expect(h.clusterProps).toBeDefined());

    const api = await import("./api");
    const releaseHold = api.holdSessionLoss();
    meResp = () => new Response(JSON.stringify({ error: { code: "unauthenticated", message: "exp" } }), { status: 401 });
    expect(await h.ws.gate()).toBe("stop");
    releaseHold(); // reports held 401 -> login screen
    await vi.waitFor(() => expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "login")).toBe(true));

    // Re-enter app -> test 401 when NOT held (line 112), then ClusterHost onLoggedOut and onDenied
    h.clusterProps = undefined;
    meResp = () => new Response(JSON.stringify({ username: "alice", csrfToken: "t", mode: "local" }));
    h.dispatch!({ e: "login", next: "ok" });
    await vi.waitFor(() => expect(h.clusterProps).toBeDefined());
    meResp = () => new Response(JSON.stringify({ error: { code: "unauthenticated", message: "exp" } }), { status: 401 });
    expect(await h.ws.gate()).toBe("stop");
    await vi.waitFor(() => expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "login")).toBe(true));

    h.clusterProps = undefined;
    meResp = () => new Response(JSON.stringify({ username: "alice", csrfToken: "t", mode: "local" }));
    h.dispatch!({ e: "login", next: "ok" });
    await vi.waitFor(() => expect(h.clusterProps).toBeDefined());
    h.clusterProps.onLoggedOut();
    await vi.waitFor(() => expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "login")).toBe(true));

    h.clusterProps = undefined;
    h.dispatch!({ e: "login", next: "ok" });
    await vi.waitFor(() => expect(h.clusterProps).toBeDefined());
    h.clusterProps.onDenied(new api.ApiError(403, "forbidden", "no"));
    await vi.waitFor(() => expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "denied")).toBe(true));
  });

  it("handles session warning banner (dismiss & sign-in again), expiry check timer, restore polling, stepUp dialog, and enroll link", async () => {
    vi.useFakeTimers();
    const now = new Date("2026-06-01T12:00:00Z").getTime();
    vi.setSystemTime(now);
    const env = stubBrowser();

    let soon = new Date(now + 4 * 60_000).toISOString(); // 4 min -> in warn phase
    let restoreStatus = 503;
    let firstMe = true;
    vi.stubGlobal("fetch", async (path: string) => {
      const p = String(path);
      if (p.endsWith("/api/session")) return jsonRes({ authenticated: true });
      if (p.endsWith("/api/auth/logout")) return jsonRes({}, 500);
      if (p.endsWith("/api/me/prefs")) return jsonRes({ prefs: {}, saved: true }); // the account preferences, read after sign-in
      if (p.endsWith("/api/trigger-restore")) return jsonRes({ error: { code: "restore_in_progress", message: "wait" } }, 503);
      if (restoreStatus === 0) throw new Error("offline");
      if (firstMe && p.endsWith("/api/me")) {
        firstMe = false;
        return jsonRes({ username: "alice", csrfToken: "t", mode: "local", expiresAt: soon }, 200);
      }
      return jsonRes({ username: "alice", csrfToken: "t", mode: "local", expiresAt: soon }, restoreStatus);
    });

    const { Root } = await import("./main");
    h.root = createNode("root");
    h.dispose = renderNode(() => createComponent(Root as any, {}) as any, h.root);
    for (let i = 0; i < 100; i++) await Promise.resolve();

    // Session warning banner is visible
    expect(textOf(h.root!)).toContain("Your session ends at");
    // StepUp dialog
    const stepup = await import("./auth/stepup");
    const sp = stepup.requestStepUp();
    expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "stepup")).toBe(true);
    stepup.finishStepUp(false);
    await expect(sp).resolves.toBe(false);

    // Dismiss button hides warning
    const dismissBtn = findAll(h.root!, "button").find((b) => textOf(b).includes("Dismiss"))!;
    dismissBtn.props.onClick();
    expect(textOf(h.root!)).not.toContain("Your session ends at");

    // Advance past expiry -> checkSession timer fires (reschedules when ok)
    await vi.advanceTimersByTimeAsync(4 * 60_000 + 1000);

    // Trigger restore_in_progress -> shows banner, polls (network error -> 503 -> 200 reloads)
    const api = await import("./api");
    await expect(api.request("/api/trigger-restore")).rejects.toThrow("wait");
    expect(textOf(h.root!)).toContain("restore of k9w's state is in progress");
    restoreStatus = 0;
    await vi.advanceTimersByTimeAsync(3000);
    restoreStatus = 200;
    await vi.advanceTimersByTimeAsync(3000);
    expect(env.loc.reload).toHaveBeenCalled();

    // Sign in again button (re-mount Root with warning visible)
    h.dispose?.();
    soon = new Date(Date.now() + 4 * 60_000).toISOString();
    firstMe = true;
    h.root = createNode("root");
    h.dispose = renderNode(() => createComponent(Root as any, {}) as any, h.root);
    for (let i = 0; i < 100; i++) await Promise.resolve();
    const againBtn = findAll(h.root!, "button").find((b) => textOf(b).includes("Sign in again"))!;
    againBtn.props.onClick();
    for (let i = 0; i < 100; i++) await Promise.resolve();
    expect(findAll(h.root!, "div").some((d) => d.props["data-screen"] === "login")).toBe(true);

    // Mount Root with enroll token -> renders LinkScreen
    h.dispose?.();
    h.root = createNode("root");
    h.dispose = renderNode(() => createComponent(Root as any, { enroll: "tok123" }) as any, h.root);
    for (let i = 0; i < 10; i++) await Promise.resolve();
  });

  it("retries unreadable state without reloading, but reloads if a poll discovers a restore", async () => {
    vi.useFakeTimers();
    const env = stubBrowser();
    let code = "state_unreadable";
    let polls = 0;
    vi.stubGlobal("fetch", async (path: string, init?: RequestInit) => {
      if (String(path).endsWith("/api/session")) return jsonRes({ authenticated: true });
      if ((init?.headers as Record<string, string>)?.["X-K9w-Background"]) polls++;
      if (code) return jsonRes({ error: { code, message: code } }, 503);
      return jsonRes({ username: "alice", mode: "dev" });
    });
    const { Root } = await import("./main");
    const api = await import("./api");
    h.root = createNode("root");
    h.dispose = renderNode(() => createComponent(Root as any, {}) as any, h.root);
    await vi.advanceTimersByTimeAsync(0);
    const notice = "k9w cannot read its state right now. Retrying…";
    expect(textOf(h.root!)).toContain(notice);
    expect(textOf(h.root!)).not.toContain("restore");
    expect(textOf(h.root!)).not.toContain("everyone signs in again");
    await expect(api.request("/api/me")).rejects.toThrow("state_unreadable");
    await vi.advanceTimersByTimeAsync(3000);
    expect(polls).toBe(1);
    expect(textOf(h.root!)).toContain(notice);

    code = "";
    await vi.advanceTimersByTimeAsync(6000);
    expect(polls).toBe(2);
    expect(textOf(h.root!)).not.toContain(notice);
    expect(h.clusterProps).toBeDefined();
    expect(env.loc.reload).not.toHaveBeenCalled();

    // A later outage leaves the mounted app in place.
    const app = h.clusterProps;
    code = "state_unreadable";
    await expect(api.request("/api/me")).rejects.toThrow("state_unreadable");
    code = "";
    await vi.advanceTimersByTimeAsync(3000);
    expect(h.clusterProps).toBe(app);
    expect(textOf(h.root!)).not.toContain(notice);
    expect(env.loc.reload).not.toHaveBeenCalled();

    code = "state_unreadable";
    await expect(api.request("/api/me")).rejects.toThrow("state_unreadable");
    code = "restore_in_progress";
    await vi.advanceTimersByTimeAsync(3000);
    expect(textOf(h.root!)).toContain("everyone signs in again");
    expect(textOf(h.root!)).not.toContain(notice);
    code = "";
    await vi.advanceTimersByTimeAsync(3000);
    expect(env.loc.reload).toHaveBeenCalledOnce();
  });

  it("a failed probe, sign-in answers that are not session codes, a plain switch of account, the expiry re-check and a restore said twice", async () => {
    vi.useFakeTimers();
    const now = new Date("2026-06-01T12:00:00Z").getTime();
    vi.setSystemTime(now);
    const env = stubBrowser();
    const err = (status: number, code: string) => jsonRes({ error: { code, message: code } }, status);
    let me: () => Response = () => err(401, "unauthenticated");
    let probes = 0;
    vi.stubGlobal("fetch", async (path: string) => {
      const p = String(path);
      if (p.endsWith("/api/session")) return (probes++, jsonRes({ error: { code: "internal", message: "down" } }, 500));
      if (p.endsWith("/api/trigger-restore")) return err(503, "restore_in_progress");
      return me();
    });
    const screen = (name: string) => findAll(h.root!, "div").some((d) => d.props["data-screen"] === name);
    const settle = async () => {
      for (let i = 0; i < 30; i++) await Promise.resolve();
    };

    const { Root } = await import("./main");
    const api = await import("./api");
    h.root = createNode("root");
    h.dispose = renderNode(() => createComponent(Root as any, {}) as any, h.root);
    await settle();
    // the probe failed: /api/me decided, and its 401 is the sign-in screen
    expect(probes).toBe(1);
    expect(screen("login")).toBe(true);

    // a second factor left with "switch account": a plain sign-in screen
    h.dispatch!({ e: "login", next: "totp", user: "alice" });
    h.dispatch!({ e: "switchAccount" });
    expect(screen("login")).toBe(true);

    // a 401 that is not about the session is an error, not a sign-in
    me = () => err(401, "invalid_credentials");
    h.dispatch!({ e: "login", next: "ok" });
    await settle();
    expect(screen("error")).toBe(true);

    // signed in, with the session ending in a minute
    const end = new Date(now + 60_000).toISOString();
    me = () => jsonRes({ username: "alice", csrfToken: "t", mode: "local", expiresAt: end });
    h.onRetry!();
    await settle();
    expect(h.clusterProps).toBeDefined();
    // denied without a reason from the server
    h.clusterProps.onDenied(new api.ApiError(403, "forbidden", ""));
    expect(screen("denied")).toBe(true);
    h.clusterProps = undefined;
    h.onRetry!();
    await settle();
    expect(h.clusterProps).toBeDefined();
    let checks = 0;
    me = () => (checks++, jsonRes({ username: "alice", csrfToken: "t", mode: "local", expiresAt: end }));
    await vi.advanceTimersByTimeAsync(60_000 + 500);
    expect(checks).toBe(1);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(checks).toBe(2);
    // the session is gone at the next look: no more looks
    me = () => (checks++, err(401, "unauthenticated"));
    await vi.advanceTimersByTimeAsync(30_000);
    expect(checks).toBe(3);
    expect(screen("login")).toBe(true);
    await vi.advanceTimersByTimeAsync(120_000);
    expect(checks).toBe(3);

    // a restore said twice polls once; a 503 polls again, then the page loads anew
    let polls = 0;
    me = () => (polls++, polls === 1 ? err(503, "restore_in_progress") : jsonRes({}));
    await expect(api.request("/api/trigger-restore")).rejects.toThrow();
    await expect(api.request("/api/trigger-restore")).rejects.toThrow();
    await vi.advanceTimersByTimeAsync(3000);
    expect(polls).toBe(1);
    expect(env.loc.reload).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(3000);
    expect(polls).toBe(2);
    expect(env.loc.reload).toHaveBeenCalledOnce();
  });

  it("an enrollment link shows the account setup with its token", async () => {
    stubBrowser();
    vi.stubGlobal("fetch", async () => jsonRes({ authenticated: false }));
    const { Root } = await import("./main");
    h.root = createNode("root");
    h.dispose = renderNode(() => createComponent(Root as any, { enroll: "tok-9" }) as any, h.root);
    await vi.waitFor(() => expect(h.dispatch).toBeDefined());
  });

  it("a Telegram Secret link shows TgSecretScreen and transitions on done", async () => {
    stubBrowser();
    vi.stubGlobal("fetch", async () => jsonRes({ authenticated: false }));
    const { Root } = await import("./main");
    h.root = createNode("root");
    h.onRetry = undefined;
    h.dispose = renderNode(() => createComponent(Root as any, { tgSecret: "sec-tok-1" }) as any, h.root);
    await vi.waitFor(() => expect(h.onRetry).toBeDefined());
    h.onRetry!();
  });

  it("shows Extend session for idle expiry while absolute lifetime remains, places warning inside .frame:not(.admin-side), and extends via non-background /api/me", async () => {
    vi.useFakeTimers();
    const now = new Date("2026-06-01T12:00:00Z").getTime();
    vi.setSystemTime(now);
    const rafCbs: FrameRequestCallback[] = [];
    stubBrowser();
    vi.stubGlobal("requestAnimationFrame", vi.fn((cb: FrameRequestCallback) => (rafCbs.push(cb), 1)));
    const queried: string[] = [];
    const mainFrame = { getBoundingClientRect: () => ({ right: 1180, bottom: 780, width: 900 }) };
    (document as any).querySelector = (sel: string) => {
      queried.push(sel);
      return sel === ".frame:not(.admin-side)" ? mainFrame : null;
    };
    vi.stubGlobal("window", { ...(window as any), innerWidth: 1200, innerHeight: 800 });

    const farAbs = new Date(now + 8 * 3600_000).toISOString();
    let idleIso = new Date(now + 4 * 60_000).toISOString();
    const meHeaders: (Record<string, string> | undefined)[] = [];
    vi.stubGlobal("fetch", async (path: string, init?: RequestInit) => {
      const p = String(path);
      if (p.endsWith("/api/session")) return jsonRes({ authenticated: true });
      if (p.endsWith("/api/me/prefs")) return jsonRes({ prefs: {}, saved: true });
      if (p.endsWith("/api/me")) meHeaders.push(init?.headers as any);
      return jsonRes({ username: "alice", csrfToken: "t", mode: "local", expiresAt: farAbs, idleExpiresAt: idleIso });
    });

    const { Root } = await import("./main");
    h.root = createNode("root");
    h.dispose = renderNode(() => createComponent(Root as any, {}) as any, h.root);
    for (let i = 0; i < 60; i++) await Promise.resolve();

    expect(textOf(h.root!)).toContain("<Extend session>");
    expect(textOf(h.root!)).not.toContain("<Sign in again>");

    // Run insideFrame placement callback before style exists (hits !st guard), then with style (selects .frame:not(.admin-side))
    const toast = findAll(h.root!, "div").find((d) => d.props["data-session-warning"] !== undefined)! as any;
    rafCbs.forEach((cb) => cb(0));
    toast.style = {};
    rafCbs.forEach((cb) => cb(0));
    expect(queried[0]).toBe(".frame:not(.admin-side)");
    expect(toast.style.right).toBe("28px");
    expect(toast.style.bottom).toBe("28px");

    // First, a transient 5xx failure shows an inline error inside the session warning
    vi.stubGlobal("fetch", async (path: string) => {
      if (String(path).endsWith("/api/me")) return new Response("err", { status: 503 });
      return jsonRes({});
    });
    const extBtn0 = findAll(h.root!, "button").find((b) => textOf(b).includes("Extend session"))!;
    extBtn0.props.onClick();
    for (let i = 0; i < 40; i++) await Promise.resolve();
    expect(textOf(h.root!)).toContain("Could not reach the server to extend your session. Try again.");

    // Clicking <Extend session> sends non-background /api/me, ignores concurrent clicks, clears the error, and clears warning once server slides idleExpiresAt
    let holdExtend!: (r: Response) => void;
    vi.stubGlobal("fetch", async (path: string, init?: RequestInit) => {
      const p = String(path);
      if (p.endsWith("/api/me")) {
        meHeaders.push(init?.headers as any);
        return new Promise<Response>((r) => (holdExtend = r));
      }
      return jsonRes({});
    });
    idleIso = new Date(now + 30 * 60_000).toISOString();
    meHeaders.length = 0;
    const extBtn = findAll(h.root!, "button").find((b) => textOf(b).includes("Extend session"))!;
    extBtn.props.onClick();
    extBtn.props.onClick(); // ignored while extending() is true
    await vi.waitFor(() => expect(meHeaders.length).toBe(1));
    holdExtend(jsonRes({ username: "alice", csrfToken: "t", mode: "local", expiresAt: farAbs, idleExpiresAt: idleIso }));
    for (let i = 0; i < 40; i++) await Promise.resolve();
    expect(meHeaders.every((hdr) => !hdr?.["X-K9w-Background"])).toBe(true);
    expect(textOf(h.root!)).not.toContain("Your session ends at");
  });

  it("applies k9w.start on root '/' when prefs arrive after paint, unless user already navigated or opened a deep link", async () => {
    const env = stubBrowser({ pathname: "/" });
    const { createRouter } = await import("./router");
    const { Root } = await import("./main");

    // 1. Opened at root "/": server prefs arrive after paint -> moves to k9w.start
    let resolvePrefs!: (r: Response) => void;
    vi.stubGlobal("fetch", async (path: string) => {
      const p = String(path);
      if (p.endsWith("/api/session")) return jsonRes({ authenticated: true });
      if (p.endsWith("/api/me/prefs")) return new Promise<Response>((r) => (resolvePrefs = r));
      return jsonRes({ username: "alice", csrfToken: "t", mode: "local" });
    });

    const r1 = createRouter(env.hist as any, "/", "");
    h.root = createNode("root");
    h.dispose = renderNode(() => createComponent(Root as any, { router: r1 }) as any, h.root);
    await vi.waitFor(() => expect(resolvePrefs).toBeDefined());
    expect(r1.route()).toEqual({ ns: "_", resource: "overview" });
    resolvePrefs(jsonRes({ prefs: { "k9w.start": "/ns/_all/pulses" }, saved: true }));
    await vi.waitFor(() => expect(r1.route()).toEqual({ ns: "_all", resource: "pulses" }));
    h.dispose();

    // 2. Opened at root "/", but user navigates before prefs arrive -> prefs do NOT move the user
    resolvePrefs = undefined as any;
    const r2 = createRouter(env.hist as any, "/", "");
    h.root = createNode("root");
    h.dispose = renderNode(() => createComponent(Root as any, { router: r2 }) as any, h.root);
    await vi.waitFor(() => expect(resolvePrefs).toBeDefined());
    r2.navigate({ ns: "shop", resource: "pods" });
    resolvePrefs(jsonRes({ prefs: { "k9w.start": "/ns/_all/pulses" }, saved: true }));
    for (let i = 0; i < 20; i++) await Promise.resolve();
    expect(r2.route()).toEqual({ ns: "shop", resource: "pods" });
    h.dispose();

    // 3. Opened at a deep link -> k9w.start is never applied
    resolvePrefs = undefined as any;
    const r3 = createRouter(env.hist as any, "/ns/shop/deployments", "");
    h.root = createNode("root");
    h.dispose = renderNode(() => createComponent(Root as any, { router: r3 }) as any, h.root);
    await vi.waitFor(() => expect(resolvePrefs).toBeDefined());
    resolvePrefs(jsonRes({ prefs: { "k9w.start": "/ns/_all/pulses" }, saved: true }));
    for (let i = 0; i < 20; i++) await Promise.resolve();
    expect(r3.route()).toEqual({ ns: "shop", resource: "deployments" });
  });
});

describe("main root: late answers and the remaining screens", () => {
  /** Mounts the app root at the stubbed address. */
  const mount = async () => {
    const { createRouter } = await import("./router");
    const { Root } = await import("./main");
    const router = createRouter(window.history as any, "/", "");
    h.dispose?.();
    h.clusterProps = undefined;
    h.root = createNode("root");
    h.dispose = renderNode(() => createComponent(Root as any, { router }) as any, h.root);
    return router;
  };
  const screen = () => findAll(h.root!, "div").map((d) => d.props["data-screen"]).filter(Boolean)[0];
  const settle = async () => {
    for (let i = 0; i < 30; i++) await Promise.resolve();
  };
  const me = { username: "alice", csrfToken: "t", mode: "local" };

  it("takes the saved start page at once in dev mode", async () => {
    const env = stubBrowser();
    env.hist.state = null;
    localStorage.setItem("k9w.start", "/ns/_all/pulses");
    vi.stubGlobal("fetch", async (path: string) => jsonRes(String(path).endsWith("/api/session") ? { authenticated: true } : { ...me, mode: "dev" }));
    const router = await mount();
    await vi.waitFor(() => expect(router.route()).toEqual({ ns: "_all", resource: "pulses" }));
  });

  it("does not move a person who signed out before the preferences arrived", async () => {
    stubBrowser();
    let prefs: ((r: Response) => void) | undefined;
    vi.stubGlobal("fetch", async (path: string) => {
      const p = String(path);
      if (p.endsWith("/api/session")) return jsonRes({ authenticated: true });
      if (p.endsWith("/api/me/prefs")) return new Promise<Response>((r) => (prefs = r));
      return jsonRes(me);
    });
    const route = await mount();
    await vi.waitFor(() => expect(prefs).toBeDefined());
    // Any request of the app answering 401 reports the session as lost.
    const { reportSessionLost } = await import("./api");
    reportSessionLost("unauthenticated");
    await vi.waitFor(() => expect(screen()).toBe("login"));
    prefs!(jsonRes({ prefs: { "k9w.start": "/ns/_all/pulses" }, saved: true }));
    await settle();
    expect(route.route()).toEqual({ ns: "_", resource: "overview" });
  });

  it("drops an answer about the account that arrives after the app is gone", async () => {
    stubBrowser();
    for (const refuseFirst of [false, true]) {
      let release: ((r: Response) => void) | undefined;
      let meCalls = 0;
      vi.stubGlobal("fetch", async (path: string) => {
        if (String(path).endsWith("/api/session")) return jsonRes({ authenticated: true });
        meCalls++;
        if (refuseFirst && meCalls === 1) return jsonRes({ error: { code: "unknown_cluster", message: "no such cluster" } }, 404);
        return new Promise<Response>((r) => (release = r));
      });
      await mount();
      await vi.waitFor(() => expect(release).toBeDefined());
      const root = h.root!;
      release!(jsonRes(me));
      h.dispose!();
      h.dispose = null;
      await settle();
      expect(textOf(root)).not.toContain("alice");
    }

    // The same, with a second attempt that fails after the app is gone.
    let fail: ((e: Error) => void) | undefined;
    let calls = 0;
    vi.stubGlobal("fetch", async (path: string) => {
      if (String(path).endsWith("/api/session")) return jsonRes({ authenticated: true });
      if (++calls === 1) return jsonRes({ error: { code: "unknown_cluster", message: "no such cluster" } }, 404);
      return new Promise<Response>((_r, j) => (fail = j));
    });
    await mount();
    await vi.waitFor(() => expect(fail).toBeDefined());
    h.dispose!();
    h.dispose = null;
    fail!(new Error("late"));
    await settle();
    expect(calls).toBe(2);

    // And the first attempt itself failing after the app is gone: nothing is shown or retried.
    let failFirst: ((e: Error) => void) | undefined;
    let firsts = 0;
    vi.stubGlobal("fetch", async (path: string) => {
      if (String(path).endsWith("/api/session")) return jsonRes({ authenticated: true });
      firsts++;
      return new Promise<Response>((_r, j) => (failFirst = j));
    });
    await mount();
    await vi.waitFor(() => expect(failFirst).toBeDefined());
    const root = h.root!;
    h.dispose!();
    h.dispose = null;
    failFirst!(new Error("too late"));
    await settle();
    expect(firsts).toBe(1);
    expect(textOf(root)).not.toContain("too late");
  });

  it("does not open another account's cached start page for someone new", async () => {
    stubBrowser();
    vi.stubGlobal("window", { ...(window as any), localStorage, sessionStorage });
    localStorage.setItem("k9w.owner:/", "bob");
    localStorage.setItem("k9w.start", "/ns/_all/pulses");
    let asked = 0;
    vi.stubGlobal("fetch", async (path: string) => {
      const p = String(path);
      if (p.endsWith("/api/session")) return jsonRes({ authenticated: true });
      if (p.endsWith("/api/me/prefs")) return (asked++, new Promise<Response>(() => {}));
      return jsonRes(me);
    });
    const router = await mount();
    await vi.waitFor(() => expect(asked).toBeGreaterThan(0));
    expect(localStorage.getItem("k9w.owner:/")).toBe("alice");
    expect(router.route().resource).not.toBe("pulses");
  });

  it("shows no reconnect error when extending finds the session already over", async () => {
    stubBrowser();
    let over = false;
    vi.stubGlobal("fetch", async (path: string) => {
      const p = String(path);
      if (p.endsWith("/api/session")) return jsonRes({ authenticated: true });
      if (p.endsWith("/api/me/prefs")) return jsonRes({ prefs: {}, saved: true });
      if (over) return jsonRes({ error: { code: "unauthenticated", message: "gone" } }, 401);
      return jsonRes({ ...me, expiresAt: new Date(Date.now() + 8 * 3600_000).toISOString(), idleExpiresAt: new Date(Date.now() + 4 * 60_000).toISOString() });
    });
    await mount();
    const extend = () => findAll(h.root!, "button").find((b) => textOf(b).includes("Extend session"));
    await vi.waitFor(() => expect(extend()).toBeDefined());
    over = true;
    extend()!.props.onClick();
    await settle();
    await vi.waitFor(() => expect(textOf(h.root!)).not.toContain("Extend session"));
    expect(textOf(h.root!)).not.toContain("Could not reach the server");
  });

  it("tries again from the error screen, and signs out from the refusal screen", async () => {
    stubBrowser();
    let answer = () => jsonRes({ error: { code: "internal", message: "boom" } }, 500);
    vi.stubGlobal("fetch", async (path: string) => (String(path).endsWith("/api/session") ? jsonRes({ authenticated: true }) : answer()));
    await mount();
    await vi.waitFor(() => expect(screen()).toBe("error"));
    answer = () => jsonRes({ error: { code: "forbidden", message: "not for you" } }, 403);
    h.onRetry!();
    await vi.waitFor(() => expect(screen()).toBe("denied"));
    h.signOut!();
    await vi.waitFor(() => expect(screen()).toBe("login"));
  });
});

describe("main root: a state poll that gets no answer", () => {
  it("gives the request up after 15 seconds and asks again", async () => {
    vi.useFakeTimers();
    stubBrowser();
    const polls: AbortSignal[] = [];
    vi.stubGlobal("fetch", async (path: string, init?: RequestInit) => {
      if (String(path).endsWith("/api/session")) return jsonRes({ authenticated: true });
      if ((init?.headers as Record<string, string>)?.["X-K9w-Background"]) {
        const signal = init!.signal!;
        polls.push(signal);
        return new Promise<Response>((_r, fail) => signal.addEventListener("abort", () => fail(new Error("aborted"))));
      }
      return jsonRes({ error: { code: "state_unreadable", message: "state_unreadable" } }, 503);
    });
    const { Root } = await import("./main");
    h.root = createNode("root");
    h.dispose = renderNode(() => createComponent(Root as any, {}) as any, h.root);
    await vi.advanceTimersByTimeAsync(3000);
    expect(polls).toHaveLength(1);
    expect(polls[0]!.aborted).toBe(false);
    await vi.advanceTimersByTimeAsync(15_000);
    expect(polls[0]!.aborted).toBe(true);
    await vi.advanceTimersByTimeAsync(3000);
    expect(polls).toHaveLength(2);
  });
});
