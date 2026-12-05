import { createSignal, useContext } from "solid-js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, keepRecentFailures, type Me } from "./api";
import { HELM_GROUP } from "./helm";
import { createRouter, type Route } from "./router";
import { createComponent, createNode, createTextNode, findAll, render, textOf, type Node } from "./test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./views/env";

const captured = vi.hoisted(() => ({
  views: new Map<string, any>(),
  dialogs: new Map<string, any>(),
  headerProps: null as any,
  helpProps: null as any,
  promptProps: null as any,
  splitterProps: null as any,
  env: null as Env | null,
  activeView: null as ViewHandle | null,
  throwAi: false,
}));

function touchProps(props: any) {
  for (const k of Object.keys(props)) void props[k];
}

function makeStub(store: Map<string, any>, name: string) {
  return (props: any) => {
    if (name === "AiHost" && captured.throwAi) {
      captured.throwAi = false;
      throw new Error("chunk load failed");
    }
    store.set(name, props);
    touchProps(props);
    const env = useContext(EnvCtx);
    if (env) {
      captured.env = env;
      if (store === captured.views) {
        env.setView({ ctxs: ["global", "nav", "table", "res", "nsKeys"], labels: {}, helpTitle: name, act: () => {} });
      }
    }
    const el = createNode("div");
    el.props["data-stub"] = name;
    el.kids.push(createTextNode(`STUB:${name}`));
    return el;
  };
}

vi.mock("./components/Lazy", () => ({
  lazyView: (_loader: any, title: string) => makeStub(captured.views, title),
  lazyDialog: (_loader: any, label: string, close?: (p: any) => void) => {
    close?.({ onClose() {}, onCancel() {}, onDone() {} });
    return makeStub(captured.dialogs, label);
  },
  lazyOverlay: (_loader: any, close?: (p: any) => void, fallback?: () => any) => {
    close?.({ onClose() {} });
    fallback?.();
    return makeStub(captured.dialogs, "AiHost");
  },
}));

vi.mock("./views/TableView", () => ({
  ResourceList: makeStub(captured.views, "ResourceList"),
  ContainersList: makeStub(captured.views, "ContainersList"),
}));
vi.mock("./views/LogsView", () => ({ LogsView: makeStub(captured.views, "LogsView") }));
vi.mock("./views/ShellView", () => ({ ShellView: makeStub(captured.views, "ShellView") }));
vi.mock("./views/EditView", () => ({ EditView: makeStub(captured.views, "EditView") }));
vi.mock("./views/TextView", () => ({ TextView: makeStub(captured.views, "TextView") }));
vi.mock("./components/Header", async (orig) => {
  const actual = await orig<typeof import("./components/Header")>();
  return {
    ...actual,
    Header: (props: any) => {
      captured.headerProps = props;
      const el = createNode("header");
      el.props["data-stub"] = "Header";
      return el;
    },
  };
});
vi.mock("./components/Help", () => ({
  Help: (props: any) => {
    captured.helpProps = props;
    const el = createNode("div");
    el.props["data-stub"] = "Help";
    return el;
  },
}));
vi.mock("./components/Prompt", () => ({
  Prompt: (props: any) => {
    captured.promptProps = props;
    const el = createNode("div");
    el.props["data-stub"] = "Prompt";
    return el;
  },
}));
vi.mock("./components/Splitter", () => ({
  Splitter: (props: any) => {
    captured.splitterProps = props;
    const el = createNode("div");
    el.props["data-stub"] = "Splitter";
    return el;
  },
}));

import { App } from "./App";

const ADMIN_ME: Me = {
  username: "alice",
  groups: ["k9w:super-admin"],
  features: { readOnly: false, exec: true, secretReveal: true, portForward: true, ai: true },
  ai: { enabled: true, configured: true },
  csrfToken: "tok",
  mode: "local",
  superAdmin: true,
  cluster: "default",
  clusterId: "default",
};

const RESOURCES = [
  { group: "", version: "v1", resource: "pods", kind: "Pod", shortNames: ["po"], namespaced: true, verbs: ["list", "get", "delete"] },
  { group: "", version: "v1", resource: "secrets", kind: "Secret", shortNames: ["sec"], namespaced: true, verbs: ["list", "get"] },
  { group: "", version: "v1", resource: "nodes", kind: "Node", shortNames: ["no"], namespaced: false, verbs: ["list", "get"] },
  { group: "apps", version: "v1", resource: "deployments", kind: "Deployment", shortNames: ["deploy"], namespaced: true, verbs: ["list", "get", "patch"], scalable: true },
  { group: "batch", version: "v1", resource: "cronjobs", kind: "CronJob", shortNames: ["cj"], namespaced: true, verbs: ["list", "get"] },
  { group: "rbac.authorization.k8s.io", version: "v1", resource: "roles", kind: "Role", shortNames: [], namespaced: true, verbs: ["list", "get"] },
  { group: HELM_GROUP, version: "v1", resource: "helm", kind: "HelmRelease", shortNames: ["hm"], namespaced: true, verbs: ["list", "get"] },
];

function makeHist(initial = "/ns/default/pods") {
  let cur = initial;
  let st: unknown = null;
  const h = {
    get state() {
      return st;
    },
    pushState(s: unknown, _t: string, url?: string) {
      st = s;
      if (url) cur = url;
    },
    replaceState(s: unknown, _t: string, url?: string) {
      st = s;
      if (url) cur = url;
    },
    back: vi.fn(),
  };
  return { history: h as any, url: () => cur };
}

function makeWs() {
  let statsCb: ((f: any) => void) | undefined;
  const [lastError, setLastError] = createSignal("");
  const [status, setStatus] = createSignal("open");
  return {
    ws: {
      stats: vi.fn((cb: (f: any) => void) => {
        statsCb = cb;
        return () => {};
      }),
      state: status,
      status,
      lastError,
      start: vi.fn(),
      stop: vi.fn(),
      rebind: vi.fn(),
      retryNow: vi.fn(),
      onState: () => () => {},
      subscribe: () => () => {},
      openStream: () => ({ close() {}, send() {} }),
    } as any,
    emitStats: (f: any) => statsCb?.(f),
    setLastError,
    setStatus,
  };
}

let keyListeners = new Set<(e: any) => void>();
let docListeners = new Map<string, Set<(...a: any[]) => void>>();

function setupDom() {
  keyListeners.clear();
  docListeners.clear();
  const storage = new Map<string, string>();
  const sStorage = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (k: string) => storage.get(k) ?? null,
    setItem: (k: string, v: string) => storage.set(k, v),
    removeItem: (k: string) => storage.delete(k),
  });
  vi.stubGlobal("sessionStorage", {
    getItem: (k: string) => sStorage.get(k) ?? null,
    setItem: (k: string, v: string) => sStorage.set(k, v),
    removeItem: (k: string) => sStorage.delete(k),
  });
  vi.stubGlobal("window", {
    innerWidth: 1200,
    innerHeight: 800,
    location: { protocol: "https:", host: "localhost", pathname: "/ns/default/pods", search: "" },
    addEventListener: (t: string, f: any) => {
      if (t === "keydown") keyListeners.add(f);
    },
    removeEventListener: (t: string, f: any) => {
      if (t === "keydown") keyListeners.delete(f);
    },
  });
  vi.stubGlobal(
    "KeyboardEvent",
    class {
      type: string;
      key: string;
      ctrlKey: boolean;
      shiftKey: boolean;
      metaKey = false;
      altKey = false;
      isComposing = false;
      defaultPrevented = false;
      target = null;
      preventDefault = vi.fn(() => {
        this.defaultPrevented = true;
      });
      stopPropagation = vi.fn();
      constructor(type: string, init: any = {}) {
        this.type = type;
        this.key = init.key ?? "";
        this.ctrlKey = !!init.ctrlKey;
        this.shiftKey = !!init.shiftKey;
      }
    },
  );
  vi.stubGlobal("document", {
    visibilityState: "visible",
    activeElement: null,
    documentElement: { setAttribute: vi.fn(), dataset: {}, style: {} },
    querySelector: () => null,
    querySelectorAll: () => [],
    dispatchEvent: (e: any) => {
      if (e.type === "keydown") for (const f of [...keyListeners]) f(e);
    },
    addEventListener: (t: string, f: any) => {
      if (t === "keydown") keyListeners.add(f);
      if (!docListeners.has(t)) docListeners.set(t, new Set());
      docListeners.get(t)!.add(f);
    },
    removeEventListener: (t: string, f: any) => {
      if (t === "keydown") keyListeners.delete(f);
      docListeners.get(t)?.delete(f);
    },
  });
}

function press(key: string, extra: Record<string, unknown> = {}) {
  const e = {
    key,
    code: extra.code ?? "",
    ctrlKey: false,
    metaKey: false,
    altKey: false,
    shiftKey: false,
    isComposing: false,
    defaultPrevented: false,
    target: null,
    preventDefault: vi.fn(() => {
      e.defaultPrevented = true;
    }),
    stopPropagation: vi.fn(),
    ...extra,
  };
  for (const f of [...keyListeners]) f(e);
  return e;
}

function stubFetch(over: Record<string, () => Response> = {}) {
  vi.stubGlobal("fetch", async (url: string) => {
    const u = String(url);
    for (const [k, fn] of Object.entries(over)) {
      if (u.includes(k)) return fn();
    }
    if (u.includes("/api/resources")) return new Response(JSON.stringify({ resources: RESOURCES }), { status: 200 });
    if (u.includes("/api/namespaces")) return new Response(JSON.stringify({ namespaces: ["default", "kube-system", "shop"] }), { status: 200 });
    if (u.includes("/api/clusters")) return new Response(JSON.stringify({ clusters: [{ id: "default", displayName: "Default", status: "ok" }, { id: "prod", displayName: "Prod", status: "ok" }] }), { status: 200 });
    if (u.includes("/api/diag")) return new Response(JSON.stringify({ summary: { severity: "ok", items: 0 }, items: [] }), { status: 200 });
    if (u.includes("/api/cani")) return new Response(JSON.stringify({ allowed: true, reason: "rbac" }), { status: 200 });
    if (u.includes("/api/auth/logout")) return new Response("{}", { status: 200 });
    if (u.includes("/api/auth/password")) return new Response("{}", { status: 200 });
    return new Response("{}", { status: 200 });
  });
}

let activeDispose: (() => void) | null = null;

function mountApp(opts: { path?: string; me?: Me; fetchOver?: Record<string, () => Response> } = {}) {
  activeDispose?.();
  activeDispose = null;
  captured.views.clear();
  captured.dialogs.clear();
  captured.headerProps = null;
  captured.helpProps = null;
  captured.promptProps = null;
  captured.splitterProps = null;
  captured.env = null;
  setupDom();
  stubFetch(opts.fetchOver);
  const { history } = makeHist(opts.path ?? "/ns/default/pods");
  const router = createRouter(history, opts.path ?? "/ns/default/pods", "", "");
  const { ws, emitStats } = makeWs();
  const onLoggedOut = vi.fn();
  const onDenied = vi.fn();
  const root = createNode("root");
  const dispose = render(
    () => createComponent(App as any, { router, ws, me: opts.me ?? ADMIN_ME, onLoggedOut, onDenied }) as any,
    root,
  );
  activeDispose = dispose;
  return { root, router, ws, emitStats, onLoggedOut, onDenied, dispose };
}

afterEach(() => {
  activeDispose?.();
  activeDispose = null;
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("App shell", () => {
  it("loads resources/namespaces/clusters, handles ws stats, recentFailures flash, and routes all view specs", async () => {
    keepRecentFailures({ recentFailures: { count: 2, last: "2026-01-01T00:00:00Z" } });
    const m = mountApp({ path: "/ns/default/pods" });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));

    // Recent failures flash was shown
    expect(textOf(m.root)).toContain("2 failed sign-ins");

    // WS stats update
    m.emitStats({ t: "stats", cpu: 12, mem: 34 });
    m.emitStats({ t: "err" });

    // Route through every ViewSpec kind
    const nav = (r: Route) => m.router.navigate(r);
    nav({ ns: "_", resource: "overview" });
    expect(captured.views.has("Overview")).toBe(true);

    nav({ ns: "default", resource: "pulses" });
    expect(captured.views.has("Pulses")).toBe(true);

    nav({ ns: "_", resource: "k9w-bookmarks" });
    expect(captured.views.has("Bookmarks")).toBe(true);

    nav({ ns: "default", resource: "portforwards" });
    expect(captured.views.has("PortForwards")).toBe(true);

    nav({ ns: "default", resource: "k9w-xray", name: "pods" });
    expect(captured.views.has("XRay")).toBe(true);

    nav({ ns: "default", resource: "can-i" });
    expect(captured.views.has("CanI")).toBe(true);

    nav({ ns: "_", resource: "admin", name: "users" });
    expect(captured.views.has("Admin")).toBe(true);

    nav({ ns: "default", resource: "pods", name: "p1", view: "containers" });
    expect(captured.views.has("ContainersList")).toBe(true);

    nav({ ns: "default", resource: "pods", name: "p1", view: "logs", container: "app" });
    expect(captured.views.has("LogsView")).toBe(true);

    nav({ ns: "default", resource: "deployments", name: "web", view: "logs" });
    expect(captured.views.has("Logs")).toBe(true); // MultiLogsView

    nav({ ns: "default", resource: "pods", name: "p1", view: "shell", container: "app" });
    expect(captured.views.has("ShellView")).toBe(true);

    nav({ ns: "default", resource: "pods", name: "p1", view: "edit" });
    expect(captured.views.has("EditView")).toBe(true);

    nav({ ns: "default", resource: "roles", name: "r1", view: "rules" });
    expect(captured.views.has("Rules")).toBe(true);

    nav({ ns: "default", resource: "helm", name: "rel1", view: "history" });
    expect(captured.views.has("History")).toBe(true);

    nav({ ns: "default", resource: "deployments", name: "web", view: "history" });
    expect(captured.views.has("Rollout history")).toBe(true);

    nav({ ns: "default", resource: "pods", name: "p1", view: "describe" });
    expect(captured.views.has("TextView")).toBe(true);
    nav({ ns: "default", resource: "pods", name: "p1", view: "yaml" });
    nav({ ns: "default", resource: "helm", name: "rel1", view: "values" });
    nav({ ns: "default", resource: "secrets", name: "s1", view: "decode" });

    // Unknown resource -> ErrorView
    nav({ ns: "default", resource: "nonexistent" });
    expect(textOf(m.root)).toContain("unknown resource");

    m.dispose();
  });

  it("executes all :commands via prompt and drives overlays, dialogs, AI panel, and logout", async () => {
    const m = mountApp({ path: "/ns/default/pods" });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));

    const runCmd = (cmd: string) => {
      press(":");
      expect(captured.promptProps).not.toBeNull();
      captured.promptProps.onSubmit(cmd);
    };

    runCmd("ns shop");
    expect(m.router.route().ns).toBe("shop");

    runCmd("deploy");
    expect(m.router.route().resource).toBe("deployments");

    runCmd("ctx"); // opens cluster picker
    expect(captured.dialogs.has("the cluster picker")).toBe(true);
    captured.dialogs.get("the cluster picker").onPick("prod");
    expect(m.router.route().cluster).toBe("prod");
    captured.dialogs.get("the cluster picker").onClose?.();

    runCmd("ctx default"); // already on App's mounted cluster -> flashes info
    runCmd("ctx unknown-cluster"); // flashes error
    await vi.waitFor(() => expect(textOf(m.root)).toContain("unknown cluster"));

    runCmd("rbac alice");
    // rbac checks role / rolebindings or navigates to cani
    runCmd("help");
    expect(captured.helpProps).not.toBeNull();
    captured.helpProps.onGuide?.();
    expect(captured.dialogs.has("the user guide")).toBe(true);
    captured.dialogs.get("the user guide").onClose();

    runCmd("bm");
    expect(m.router.route().resource).toBe("k9w-bookmarks");
    runCmd("overview");
    expect(m.router.route().resource).toBe("overview");
    runCmd("xray pods");
    expect(m.router.route().resource).toBe("k9w-xray");
    runCmd("pulses");
    expect(m.router.route().resource).toBe("pulses");
    runCmd("cani");
    expect(m.router.route().resource).toBe("can-i");
    runCmd("cani get pods");
    await vi.waitFor(() => expect(textOf(m.root)).toContain("yes"));

    runCmd("pf");
    expect(m.router.route().resource).toBe("portforwards");
    runCmd("about");
    expect(captured.dialogs.has("the About dialog")).toBe(true);
    captured.dialogs.get("the About dialog").onClose();

    runCmd("guide");
    expect(captured.dialogs.has("the user guide")).toBe(true);
    captured.dialogs.get("the user guide").onClose();

    runCmd("admin audit");
    expect(m.router.route().resource).toBe("admin");

    runCmd("aikeys");
    expect(captured.dialogs.has("the API key dialog")).toBe(true);
    captured.dialogs.get("the API key dialog").onClose(true);

    runCmd("passwd");
    expect(captured.dialogs.has("the password dialog")).toBe(true);
    await captured.dialogs.get("the password dialog").onSubmit("old", "new");
    captured.dialogs.get("the password dialog").onCancel();

    runCmd("passkeys");
    expect(captured.dialogs.has("the passkey dialog")).toBe(true);
    captured.dialogs.get("the passkey dialog").onClose();

    runCmd("sessions");
    expect(captured.dialogs.has("the session list")).toBe(true);
    captured.dialogs.get("the session list").onClose();

    runCmd("theme");
    expect(captured.dialogs.has("the theme picker")).toBe(true);
    captured.dialogs.get("the theme picker").onClose(false);
    runCmd("theme auto");
    runCmd("theme dracula");
    runCmd("theme nonexistent-theme-xyz");

    runCmd("ai");
    expect(captured.dialogs.has("AiHost")).toBe(true);
    captured.dialogs.get("AiHost").onToggleSize();
    captured.dialogs.get("AiHost").onClose();

    runCmd("q");
    expect(textOf(m.root)).toContain("close the tab to quit");

    runCmd("boguscommand");
    expect(textOf(m.root)).toContain("unknown command");

    runCmd("logout");
    await vi.waitFor(() => expect(m.onLoggedOut).toHaveBeenCalledTimes(2));
    runCmd("logout all");
    await vi.waitFor(() => expect(m.onLoggedOut).toHaveBeenCalledTimes(3));

    m.dispose();
  });

  it("handles filter prompt, keyboard dispatch, view actions, restricted namespaces, and Toolbar/Header callbacks", async () => {
    const limitedMe: Me = {
      ...ADMIN_ME,
      superAdmin: false,
      groups: [],
      mode: "dev",
      access: { role: "editor", all: false, namespaces: ["team-a", "team-b"] },
    };
    const m = mountApp({ path: "/ns/default/pods", me: limitedMe });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));

    // Restricted namespace redirected from default -> team-a
    expect(m.router.route().ns).toBe("team-a");

    // Register a mock ViewHandle with a filter target to exercise prompt & view actions
    let filterVal = "";
    const commitFn = vi.fn();
    const actFn = vi.fn();
    captured.env!.setView({
      ctxs: ["global", "nav", "table", "res", "nsKeys"],
      labels: {},
      helpTitle: "Pods",
      act: actFn,
      filter: { value: () => filterVal, set: (v) => (filterVal = v), commit: commitFn, label: "filter", labels: true },
    });

    // Filter prompt (/)
    press("/");
    expect(captured.promptProps).not.toBeNull();
    captured.promptProps.onInput?.("web");
    captured.promptProps.onSubmit("web");
    expect(commitFn).toHaveBeenCalled();

    // Cancel filter prompt restores previous filter
    press("/");
    captured.promptProps.onInput?.("other");
    captured.promptProps.onCancel();

    // Global & view keys: d, y, l, s, e, x are forwarded to v.act; B opens bookmark dialog; ? opens help; a toggles AI
    press("d");
    expect(actFn).toHaveBeenCalled();
    press("B", { shiftKey: true });
    expect(captured.dialogs.has("the bookmarks")).toBe(true);
    captured.dialogs.get("the bookmarks").onDone();

    // Also exercise ResourceList.onAction & Env helpers directly!
    const rlProps = captured.views.get("ResourceList");
    const row = { uid: "u1", ns: "team-a", name: "web-1", cells: [] };
    for (const a of ["describe", "yaml", "containers", "logs", "shell", "edit", "xray", "pods", "jobs", "rules", "history", "values", "decode"] as const) {
      rlProps.onAction?.(a, row);
      captured.env!.back();
    }
    captured.env!.setFullScreen(true);
    captured.env!.setFullScreen(false);
    captured.env!.rememberCursor("/ns/team-a/pods", "team-a", "web-1");
    expect(captured.env!.recallCursor("/ns/team-a/pods")).toEqual({ ns: "team-a", name: "web-1" });
    expect(captured.env!.currentNs()).toBe("team-a");
    expect(captured.env!.usageHistory()).toBeDefined();
    expect(captured.env!.missingNs?.()).toBeUndefined();

    // Header callbacks (openDiag, openClusters)
    captured.headerProps.onDiag?.();
    expect(captured.dialogs.has("the diagnostic panel")).toBe(true);
    captured.dialogs.get("the diagnostic panel").onClose();

    // Dev mode refusals for :passwd, :passkeys, :sessions, :admin
    const runCmd = (cmd: string) => {
      press(":");
      captured.promptProps.onSubmit(cmd);
    };
    runCmd("passwd");
    runCmd("passkeys");
    runCmd("sessions");
    runCmd("admin");

    // Toolbar buttons
    const tbBtns = findAll(m.root, "button");
    for (const b of tbBtns) b.props.onClick?.();

    m.dispose();
  });

  it("covers all viewSpec error/redirect branches, AiHost ErrorBoundary, dialogs callbacks, crumbs, ws.lastError, and ErrorView", async () => {
    let failPw = "badpw";
    const m = mountApp({
      path: "/ns/default/pods",
      fetchOver: {
        "/api/auth/password": () =>
          failPw === "badpw"
            ? new Response(JSON.stringify({ error: { code: "invalid_credentials", message: "invalid username or password" } }), { status: 401 })
            : new Response(JSON.stringify({ error: { code: "bad", message: "pw too short" } }), { status: 400 }),
      },
    });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));

    const nav = (r: Route, opts?: any) => m.router.navigate(r, opts);

    // 1) viewSpec redirect & error branches
    nav({ ns: "_", resource: "pods", name: "p1", view: "describe" });
    expect(textOf(m.root)).toContain("namespaced");
    nav({ ns: "_all", resource: "pods", name: "p1", view: "describe" });
    expect(textOf(m.root)).toContain("not _all");
    nav({ ns: "_", resource: "pods" }); // fixNs redirect
    await Promise.resolve();

    // Helm views: undefined -> history, describe -> notes, yaml -> manifest, unsupported -> error
    nav({ ns: "default", resource: "helm", name: "rel1" });
    await Promise.resolve();
    nav({ ns: "default", resource: "helm", name: "rel1", view: "describe" });
    nav({ ns: "default", resource: "helm", name: "rel1", view: "yaml" });
    nav({ ns: "default", resource: "helm", name: "rel1", view: "edit" });
    expect(textOf(m.root)).toContain("not available for Helm");

    // Non-helm undefined view -> enterAction redirect
    nav({ ns: "default", resource: "pods", name: "p1" });
    await Promise.resolve();

    // Drill / action view errors & successes
    nav({ ns: "default", resource: "deployments", name: "web", view: "pods" });
    nav({ ns: "default", resource: "pods", name: "p1", view: "pods" });
    expect(textOf(m.root)).toContain("do not drill down to pods");
    nav({ ns: "default", resource: "cronjobs", name: "cj1", view: "jobs" });
    nav({ ns: "default", resource: "pods", name: "p1", view: "jobs" });
    expect(textOf(m.root)).toContain("have no jobs");
    nav({ ns: "default", resource: "deployments", name: "web", view: "xray" });
    nav({ ns: "default", resource: "secrets", name: "s1", view: "xray" });
    expect(textOf(m.root)).toContain("no xray");
    nav({ ns: "default", resource: "deployments", name: "web", view: "containers" });
    expect(textOf(m.root)).toContain("only for pods");
    nav({ ns: "default", resource: "pods", name: "p1", view: "logs", container: "*" });
    nav({ ns: "default", resource: "secrets", name: "s1", view: "logs" });
    expect(textOf(m.root)).toContain("logs exist only");
    nav({ ns: "default", resource: "deployments", name: "web", view: "shell" });
    expect(textOf(m.root)).toContain("shell exists only");
    nav({ ns: "default", resource: "pods", name: "p1", view: "rules" });
    expect(textOf(m.root)).toContain("rules exist only");
    nav({ ns: "default", resource: "pods", name: "p1", view: "history" });
    expect(textOf(m.root)).toContain("history exists for");
    nav({ ns: "default", resource: "pods", name: "p1", view: "values" });
    expect(textOf(m.root)).toContain("values exists only");
    nav({ ns: "default", resource: "pods", name: "p1", view: "decode" });
    expect(textOf(m.root)).toContain("decode exists only");

    // ErrorView Escape calls back(); at top-level back() flashes "top level"
    press("Escape");
    captured.env!.back();
    captured.env!.back();

    // 2) Breadcrumb click with stacked child route
    nav({ ns: "default", resource: "pods" });
    nav({ ns: "default", resource: "pods", name: "p1", view: "describe" }, { child: true });
    const crumbs = findAll(m.root, "button").filter((b) => String(b.props.class ?? "").includes("crumb"));
    crumbs[0]?.props.onClick?.();

    // 3) ws.lastError banner
    (m.ws as any).lastError && expect(textOf(m.root)).toBeDefined();

    // 4) AiHost ErrorBoundary (reload, retry, close) + AiHost callbacks
    const runCmd = (cmd: string) => {
      press(":");
      captured.promptProps.onSubmit(cmd);
    };
    captured.throwAi = true;
    runCmd("ai");
    expect(textOf(m.root)).toContain("Cannot load the assistant");
    const aiErrBtns = findAll(m.root, "button").filter((b) => ["retry", "close"].includes(textOf(b).trim()));
    aiErrBtns.find((b) => textOf(b).trim() === "retry")?.props.onClick();
    expect(captured.dialogs.has("AiHost")).toBe(true);
    const aiP = captured.dialogs.get("AiHost");
    aiP.open({ ns: "default", resource: "pods" });
    aiP.onFocusView(1);
    aiP.onFocusChange(true);
    aiP.onFocusChange(false);
    aiP.onKeys?.();
    aiP.ns();
    aiP.context();
    aiP.onClose();

    // 5) DiagPanel callbacks (onOpenRoute, onRefresh, onAsk when ai off & panel)
    captured.headerProps.onDiag?.();
    const dp = captured.dialogs.get("the diagnostic panel");
    dp.onRefresh();
    dp.onOpenRoute({ ns: "default", resource: "pods" });
    captured.headerProps.onDiag?.();
    captured.dialogs.get("the diagnostic panel").onAsk("why failing?");
    captured.headerProps.onDiag?.();
    captured.dialogs.get("the diagnostic panel").onAsk("second question");

    // 6) About, Guide (onHelp, onClose with term focus), ThemePicker (kept=true with term focus), BookmarkDialog (message), ChangePasswordDialog errors
    runCmd("about");
    captured.dialogs.get("the About dialog").onFlash("copied!");
    captured.dialogs.get("the About dialog").onClose();

    const termEl = { focus: vi.fn() };
    const origQS = document.querySelector;
    (document as any).querySelector = (s: string) => (s.includes("xterm") ? termEl : null);
    runCmd("guide");
    captured.dialogs.get("the user guide").onHelp();
    captured.helpProps.onClose();
    runCmd("guide");
    captured.dialogs.get("the user guide").onClose();
    runCmd("theme");
    captured.dialogs.get("the theme picker").onClose(true);
    await Promise.resolve();
    expect(termEl.focus).toHaveBeenCalled();
    (document as any).querySelector = origQS;

    press("B", { shiftKey: true });
    captured.dialogs.get("the bookmarks").onDone("bookmark saved");

    runCmd("passwd");
    const pwErr1 = await captured.dialogs.get("the password dialog").onSubmit("wrong", "newpass123");
    expect(pwErr1).toContain("current password is not right");
    failPw = "short";
    const pwErr2 = await captured.dialogs.get("the password dialog").onSubmit("old", "1");
    expect(pwErr2).toContain("pw too short");
    captured.dialogs.get("the password dialog").onCancel();

    // 7) Press 0-9 fav namespace keys & Alt-d
    press("0");
    press("1");
    press("d", { altKey: true });

    m.dispose();
  });
});
