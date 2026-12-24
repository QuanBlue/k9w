// Tests for slow / hung Kubernetes API server resilience:
// - AbortController on navigation / unmount
// - Client-side read timeout -> inline problem panel with Retry + r key
// - Backend 504 apiserver_timeout / 503 apiserver_unavailable vs state_unreadable / restore_in_progress
// - Stale data preserved with "stale · retrying" badge
// - Recovery clears problem/stale state
// - Hung request never blocks another view's fetch (and duplicate concurrent reads coalesce)
// - Slow wait (>3s) shows "Waiting for the API server… (Ns)" and header "API server slow" hint

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "./test/renderer";

vi.mock("./test/renderer", async (orig) => {
  const m = await orig<typeof import("./test/renderer")>();
  return {
    ...m,
    createElement: (tag: string) => {
      const n = m.createElement(tag) as any;
      n.clientWidth = 800;
      n.clientHeight = 400;
      n.scrollWidth = 800;
      n.scrollHeight = 400;
      n.scrollTop = 0;
      n.scrollLeft = 0;
      n.offsetWidth = 800;
      n.offsetHeight = 24;
      n.style = { setProperty() {}, removeProperty() {} };
      n.getBoundingClientRect = () => ({ width: 380, height: 24, top: 0, left: 0, right: 380, bottom: 24 });
      n.querySelectorAll = () => [];
      n.querySelector = () => null;
      n.select = () => {};
      n.addEventListener = () => {};
      n.removeEventListener = () => {};
      return n;
    },
  };
});
import { ApiError, DEFAULT_READ_TIMEOUT_MS, getDescribe, getNamespaces, request, setStatePauseHandler } from "./api";
import { classifyApiError, classifyWsError, isAbortError, TIMEOUT_TITLE, UNAVAILABLE_TITLE } from "./apiProblem";
import { Header } from "./components/Header";
import { canBindRetry, withRetryCtx } from "./keys";
import { createRouter } from "./router";
import { createTableModel } from "./table/model";
import { SLOW_WAIT_MS, viewsSlow } from "./viewLoad";
import { EnvCtx, type Env, type ViewHandle } from "./views/env";
import { ResourceList, TableFrame } from "./views/TableView";
import { TextView } from "./views/TextView";
import { FALLBACK, Registry } from "./resources";
import type { TableFrame as WireTableFrame } from "./ws/protocol";

function makeStubEnv(path = "/ns/default/pods") {
  const router = createRouter({ pushState: vi.fn(), replaceState: vi.fn() } as unknown as History, path, "");
  let lastView: ViewHandle | null = null;
  let onFrame: ((f: WireTableFrame) => void) | undefined;
  const unsub = vi.fn();
  const subscribe = vi.fn((_gvr: string, _ns: string, cb: (f: WireTableFrame) => void) => {
    onFrame = cb;
    return unsub;
  });
  const retryNow = vi.fn();
  const flash = vi.fn();
  const back = vi.fn();
  const env: Env = {
    ws: { subscribe, retryNow } as unknown as Env["ws"],
    reg: new Registry(FALLBACK),
    router,
    me: {
      username: "alice",
      groups: [],
      features: { readOnly: false, exec: true, secretReveal: true, portForward: true },
      csrfToken: "tok",
    },
    currentNs: () => "default",
    flash,
    back,
    setView: (v) => (lastView = v),
    setFullScreen: vi.fn(),
    rememberCursor: vi.fn(),
    recallCursor: () => undefined,
    usageHistory: () => [],
  };
  return {
    env,
    router,
    subscribe,
    unsub,
    retryNow,
    flash,
    back,
    view: () => lastView,
    frame: (f: WireTableFrame) => onFrame?.(f),
  };
}

describe("API client timeouts, aborts, deduplication, and error classification", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    setStatePauseHandler(undefined);
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("times out a hung GET read after DEFAULT_READ_TIMEOUT_MS and aborts its fetch signal", async () => {
    let seenSignal: AbortSignal | undefined;
    vi.stubGlobal(
      "fetch",
      vi.fn((_url: string, init?: RequestInit) => {
        seenSignal = init?.signal ?? undefined;
        return new Promise<Response>((_res, rej) => {
          init?.signal?.addEventListener("abort", () => rej(new DOMException("aborted", "AbortError")), { once: true });
        });
      }),
    );

    const p = getDescribe("_/v1/pods/default/hung").catch((e) => e);
    await vi.advanceTimersByTimeAsync(DEFAULT_READ_TIMEOUT_MS + 10);
    const err = await p;
    expect(seenSignal?.aborted).toBe(true);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.code).toBe("timeout");
    expect(classifyApiError(err)).toMatchObject({ kind: "timeout", title: TIMEOUT_TITLE });
  });

  it("classifies backend 504 apiserver_timeout and 503 apiserver_unavailable without confusing state_unreadable or restore_in_progress", async () => {
    const onPause = vi.fn();
    setStatePauseHandler(onPause);

    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ error: { code: "apiserver_timeout", message: "context deadline exceeded" } }), { status: 504 }));
    const err504 = await request("/api/describe/_/v1/pods/default/slow").catch((e) => e);
    expect(classifyApiError(err504)).toMatchObject({ kind: "timeout", title: TIMEOUT_TITLE, detail: "context deadline exceeded" });
    expect(onPause).not.toHaveBeenCalled();

    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ error: { code: "apiserver_unavailable", message: "dial tcp refused" } }), { status: 503 }));
    const err503 = await request("/api/describe/_/v1/pods/default/down").catch((e) => e);
    expect(classifyApiError(err503)).toMatchObject({ kind: "unavailable", title: UNAVAILABLE_TITLE, detail: "dial tcp refused" });
    expect(onPause).not.toHaveBeenCalled();

    // state_unreadable and restore_in_progress still trigger onStatePause and are NOT classified as apiserver_unavailable.
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ error: { code: "state_unreadable", message: "keys unreadable" } }), { status: 503 }));
    const errState = await request("/api/describe/_/v1/pods/default/s").catch((e) => e);
    expect(onPause).toHaveBeenCalledWith("state_unreadable");
    expect(classifyApiError(errState).kind).toBe("error");

    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ error: { code: "restore_in_progress", message: "restoring" } }), { status: 503 }));
    const errRestore = await request("/api/describe/_/v1/pods/default/r").catch((e) => e);
    expect(onPause).toHaveBeenCalledWith("restore_in_progress");
    expect(classifyApiError(errRestore).kind).toBe("error");
  });

  it("coalesces duplicate concurrent resource GETs and only aborts the fetch when all waiters abort", async () => {
    let fetchCount = 0;
    let sharedSignal: AbortSignal | undefined;
    let resolveFetch!: (r: Response) => void;
    vi.stubGlobal(
      "fetch",
      vi.fn((_url: string, init?: RequestInit) => {
        fetchCount++;
        sharedSignal = init?.signal ?? undefined;
        return new Promise<Response>((res, rej) => {
          resolveFetch = res;
          init?.signal?.addEventListener("abort", () => rej(new DOMException("aborted", "AbortError")), { once: true });
        });
      }),
    );

    const c1 = new AbortController();
    const c2 = new AbortController();
    const p1 = getNamespaces({ signal: c1.signal });
    const p2 = getNamespaces({ signal: c2.signal });
    expect(fetchCount).toBe(1);

    // Aborting caller 1 rejects caller 1 but keeps the shared fetch alive for caller 2.
    c1.abort();
    const e1 = await p1.catch((e) => e);
    expect(isAbortError(e1)).toBe(true);
    expect(sharedSignal?.aborted).toBe(false);

    resolveFetch(new Response(JSON.stringify({ namespaces: ["kube-system", "default"] }), { status: 200 }));
    await expect(p2).resolves.toEqual(["default", "kube-system"]);

    // When all waiters abort, the underlying fetch is aborted immediately.
    const c3 = new AbortController();
    const p3 = getNamespaces({ signal: c3.signal });
    expect(fetchCount).toBe(2);
    c3.abort();
    const e3 = await p3.catch((e) => e);
    expect(isAbortError(e3)).toBe(true);
    expect(sharedSignal?.aborted).toBe(true);
  });

  it("a hung request does not block another view's fetch and aborts cleanly on cancel", async () => {
    const signals = new Map<string, AbortSignal | undefined>();
    vi.stubGlobal(
      "fetch",
      vi.fn((url: string, init?: RequestInit) => {
        signals.set(url, init?.signal ?? undefined);
        if (url.includes("/hung-pod")) {
          return new Promise<Response>((_res, rej) => {
            init?.signal?.addEventListener("abort", () => rej(new DOMException("aborted", "AbortError")), { once: true });
          });
        }
        return Promise.resolve(new Response(JSON.stringify({ text: "Name: fast-pod" }), { status: 200 }));
      }),
    );

    const hungCtrl = new AbortController();
    const hungReq = getDescribe("_/v1/pods/default/hung-pod", { signal: hungCtrl.signal }).catch((e) => e);
    const fastReq = getDescribe("_/v1/pods/default/fast-pod");

    // Fast view completes immediately while the hung request is still pending.
    await expect(fastReq).resolves.toEqual({ text: "Name: fast-pod" });
    expect(signals.get("/api/describe/_/v1/pods/default/hung-pod")?.aborted).toBe(false);

    // Navigating away aborts the hung request immediately.
    hungCtrl.abort();
    const aborted = await hungReq;
    expect(isAbortError(aborted)).toBe(true);
    expect(signals.get("/api/describe/_/v1/pods/default/hung-pod")?.aborted).toBe(true);
  });

  it("classifies WS error frames and checks retry key clash safety", () => {
    expect(classifyWsError({ code: 504, reason: "apiserver_timeout", message: "deadline" })).toMatchObject({
      kind: "timeout",
      title: TIMEOUT_TITLE,
      detail: "deadline",
      retrying: true,
    });
    expect(classifyWsError({ code: 503, reason: "apiserver_unavailable", message: "refused" })).toMatchObject({
      kind: "unavailable",
      title: UNAVAILABLE_TITLE,
      detail: "refused",
      retrying: true,
    });
    // "r" is free in pods, text, logs, nodes — clashes with restart (Deployments), helm, rbac.
    expect(canBindRetry(["global", "nav", "table", "res", "pod"])).toBe(true);
    expect(canBindRetry(["global", "nav", "text"])).toBe(true);
    expect(canBindRetry(["global", "nav", "logs"])).toBe(true);
    expect(canBindRetry(["global", "nav", "table", "res", "restart"])).toBe(false);
    expect(canBindRetry(["global", "nav", "table", "res", "helm"])).toBe(false);
    expect(canBindRetry(["global", "nav", "table", "res", "rbac"])).toBe(false);
    expect(withRetryCtx(["global", "nav", "text"], true)).toContain("retry");
    expect(withRetryCtx(["global", "nav", "table", "res", "restart"], true)).not.toContain("retry");
  });
});

describe("Per-view slow wait, problem panel, stale badge, recovery, and abort on navigation", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.stubGlobal("ResizeObserver", class {
      observe() {}
      disconnect() {}
    });
    vi.stubGlobal("document", {
      hidden: false,
      activeElement: null,
      fonts: { ready: Promise.resolve(), addEventListener() {}, removeEventListener() {} },
      addEventListener() {},
      removeEventListener() {},
      getElementById: () => null,
    });
    vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
      cb(0);
      return 1;
    });
    vi.stubGlobal("cancelAnimationFrame", () => {});
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("TextView aborts hung fetch on unmount/navigation, shows Waiting after 3s, shows timeout problem panel, and recovers on Retry", async () => {
    const signals: (AbortSignal | undefined)[] = [];
    let attempt = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn((url: string, init?: RequestInit) => {
        if (!url.includes("/api/describe/")) return Promise.resolve(new Response("{}", { status: 200 }));
        signals.push(init?.signal ?? undefined);
        attempt++;
        if (attempt === 1) {
          // First mount: hangs forever until unmounted (abort on navigation).
          return new Promise<Response>((_res, rej) => {
            init?.signal?.addEventListener("abort", () => rej(new DOMException("aborted", "AbortError")), { once: true });
          });
        }
        if (attempt === 2) {
          // Second mount: returns 504 apiserver_timeout.
          return Promise.resolve(new Response(JSON.stringify({ error: { code: "apiserver_timeout", message: "timed out" } }), { status: 504 }));
        }
        // Retry: succeeds.
        return Promise.resolve(new Response(JSON.stringify({ text: "Name: web-0\nNamespace: default" }), { status: 200 }));
      }),
    );

    const podRes = new Registry(FALLBACK).byGroupResource("", "pods")!;

    // 1) Hung describe view: immediately shows loading, after 3s shows "Waiting for the API server… (3s)" and sets viewsSlow() > 0;
    // unmounting aborts the fetch and clears viewsSlow().
    const t1 = makeStubEnv("/ns/default/pods/web-0/describe");
    const root1 = createNode("root");
    const hdrRoot = createNode("hdr");
    const dHdr = render(
      () => createComponent(Header as any, { me: t1.env.me, nsHints: [], hints: [], get apiSlow() { return viewsSlow() > 0; } }),
      hdrRoot,
    );
    const d1 = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t1.env,
          get children() {
            return createComponent(TextView as any, { route: t1.router.route(), res: podRes, kind: "describe" });
          },
        }),
      root1,
    );
    expect(viewsSlow()).toBe(0);
    expect(textOf(hdrRoot)).not.toContain("API server slow");
    expect(textOf(root1)).not.toContain("Waiting for the API server");

    await vi.advanceTimersByTimeAsync(SLOW_WAIT_MS);
    expect(viewsSlow()).toBeGreaterThan(0);
    expect(textOf(root1)).toContain("Waiting for the API server… (3s)");
    expect(textOf(hdrRoot)).toContain("API server slow");

    await vi.advanceTimersByTimeAsync(9_000);
    expect(textOf(root1)).toContain("Waiting for the API server… (12s)");

    // Navigating away / unmounting aborts the hung fetch and clears the header hint.
    d1();
    expect(signals[0]?.aborted).toBe(true);
    expect(viewsSlow()).toBe(0);
    expect(textOf(hdrRoot)).not.toContain("API server slow");
    dHdr();

    // 2) Timeout -> inline problem panel with Retry button + "r" shortcut -> recovery clears problem state.
    const t2 = makeStubEnv("/ns/default/pods/web-0/describe");
    const root2 = createNode("root2");
    const d2 = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t2.env,
          get children() {
            return createComponent(TextView as any, { route: t2.router.route(), res: podRes, kind: "describe" });
          },
        }),
      root2,
    );
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(root2)).toContain(TIMEOUT_TITLE);
    expect(textOf(root2)).toContain("Retry");
    expect(t2.view()?.ctxs).toContain("retry");

    // Press "r" to retry -> recovers and clears the problem panel.
    t2.view()!.act({ action: "retry" } as any, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(root2)).not.toContain(TIMEOUT_TITLE);
    expect(textOf(root2)).toContain("Name: web-0");
    d2();
  });

  it("ResourceList keeps stale rows with 'stale · retrying' badge on apiserver_timeout and clears state on recovery", async () => {
    const t = makeStubEnv("/ns/default/pods");
    const podRes = new Registry(FALLBACK).byGroupResource("", "pods")!;
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t.env,
          get children() {
            return createComponent(ResourceList as any, { route: t.router.route(), res: podRes });
          },
        }),
      root,
    );

    // Waiting > 3s before first frame shows elapsed seconds and sets viewsSlow().
    await vi.advanceTimersByTimeAsync(SLOW_WAIT_MS);
    expect(textOf(root)).toContain("Waiting for the API server… (3s)");
    expect(viewsSlow()).toBeGreaterThan(0);

    // First data arrives: clears waiting and renders rows.
    t.frame({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    t.frame({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "default", name: "web-0", cells: ["web-0"] }] });
    expect(viewsSlow()).toBe(0);
    expect(textOf(root)).toContain("web-0");

    // Per-subscription apiserver_timeout arrives: keeps web-0 and shows "stale · retrying" badge!
    t.frame({ id: "1", t: "err", code: 504, reason: "apiserver_timeout", message: "context deadline exceeded" });
    expect(textOf(root)).toContain("web-0");
    expect(textOf(root)).toContain("stale · retrying");
    expect(textOf(root)).toContain(TIMEOUT_TITLE);
    expect(textOf(root)).toContain("Retry");

    // Server recovers and sends fresh rows/diff: clears stale badge and problem!
    t.frame({ id: "1", t: "diff", upd: [{ uid: "u1", ns: "default", name: "web-0", cells: ["web-0"] }] });
    expect(textOf(root)).toContain("web-0");
    expect(textOf(root)).not.toContain("stale · retrying");
    expect(textOf(root)).not.toContain(TIMEOUT_TITLE);
    dispose();
  });

  it("TableFrame with 0 rows shows inline problem panel on apiserver_unavailable and clears on recovery", () => {
    const t = makeStubEnv("/ns/default/pods");
    const m = createTableModel();
    const root = createNode("root");
    const onRetry = vi.fn();
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: t.env,
          get children() {
            return createComponent(TableFrame as any, { m, title: "Pods", scope: "default", namespaced: true, label: "Pods", onRetry, retryKey: true });
          },
        }),
      root,
    );

    m.apply({ id: "1", t: "err", code: 503, reason: "apiserver_unavailable", message: "connection refused" });
    expect(textOf(root)).toContain(UNAVAILABLE_TITLE);
    expect(textOf(root)).toContain("Retrying automatically");
    const retryBtn = findAll(root, "button").find((b) => textOf(b).includes("Retry"))!;
    retryBtn.props.onClick();
    expect(onRetry).toHaveBeenCalledTimes(1);

    // Recovery clears problem panel.
    m.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
    m.apply({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "default", name: "api-1", cells: ["api-1"] }] });
    expect(textOf(root)).not.toContain(UNAVAILABLE_TITLE);
    expect(textOf(root)).toContain("api-1");
    dispose();
    m.dispose();
  });
});

describe("503 refusals that are not an outage", () => {
  it("are reported as plain errors", () => {
    for (const code of ["busy", "cluster_checking", "client_too_slow"]) expect(classifyApiError(new ApiError(503, code, "try later")).kind).toBe("error");
    expect(classifyApiError(new ApiError(503, "other", "down")).kind).toBe("unavailable");
  });

  it("classifies a socket frame without a message", () => {
    expect(classifyWsError({ code: 504 })).toMatchObject({ kind: "timeout", retrying: true });
  });

  it("keeps the caller's retrying choice", () => {
    expect(classifyWsError({ code: 504 }, { retrying: false }).retrying).toBe(false);
  });
});
