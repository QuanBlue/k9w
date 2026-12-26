import { terminals } from "./term/sessions";
import { createSignal, useContext } from "solid-js";
import { afterEach, describe, expect, it, vi } from "vitest";
import { linkedConv, setLinkedConv } from "./ai/convLink";
import { keepRecentFailures, type Me } from "./api";
import { openRowMenu } from "./components/ContextMenu";
import { HELM_GROUP } from "./helm";
import { createRouter, type Route } from "./router";
import { createComponent, createNode, createTextNode, findAll, render, textOf } from "./test/renderer";
import { RETAIN_MAX_MS, trackViewLoading } from "./viewLoad";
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
  loaders: [] as { name: string; load: () => Promise<{ default: unknown }> }[],
  snap: null as null | ((host: Element, skip: (el: Element) => boolean) => { nodes: any[]; scrolls: [number, number, number][] } | null),
  restoreScrolls: vi.fn(),
  ctxMenu: null as null | { x: number; y: number; title: string; items: { label: string; key?: string; danger?: boolean; run: () => void }[] },
}));

vi.mock("./test/renderer", async (orig) => {
  const mod = await orig<typeof import("./test/renderer")>();
  return {
    ...mod,
    createElement: (tag: string) => {
      const n = mod.createElement(tag) as any;
      n.appendChild = vi.fn();
      return n;
    },
  };
});

vi.mock("./components/ContextMenu", async (orig) => {
  const mod = await orig<typeof import("./components/ContextMenu")>();
  return {
    ...mod,
    openContextMenu: (m: any) => {
      captured.ctxMenu = m;
    },
  };
});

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
  lazyView: (loader: any, title: string) => {
    captured.loaders.push({ name: title, load: loader });
    return makeStub(captured.views, title);
  },
  lazyDialog: (loader: any, label: string, close?: (p: any) => void) => {
    captured.loaders.push({ name: label, load: loader });
    close?.({ onClose() {}, onCancel() {}, onDone() {} });
    const Stub = makeStub(captured.dialogs, label) as any;
    if (label !== "the help") return Stub;
    return (props: any) => {
      captured.helpProps = props;
      return Stub(props);
    };
  },
  lazyOverlay: (loader: any, close?: (p: any) => void, fallback?: () => any) => {
    captured.loaders.push({ name: "AiHost", load: loader });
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
      touchProps(props);
      captured.env = useContext(EnvCtx) ?? captured.env;
      const el = createNode("header");
      el.props["data-stub"] = "Header";
      return el;
    },
  };
});
vi.mock("./components/Prompt", () => ({
  Prompt: (props: any) => {
    captured.promptProps = props;
    touchProps(props);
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
// The screen kept under a loading view is a still copy of real DOM nodes: this renderer has none (viewLoad.test.ts covers it).
vi.mock("./viewLoad", async (orig) => {
  const mod = await orig<typeof import("./viewLoad")>();
  return {
    ...mod,
    snapshotScreen: (host: Element, skip: (el: Element) => boolean) => (captured.snap ? captured.snap(host, skip) : null),
    restoreScrolls: (nodes: any[], scrolls: any[]) => captured.restoreScrolls(nodes, scrolls),
  };
});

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
let winListeners = new Map<string, Set<(...a: any[]) => void>>();

function setupDom() {
  keyListeners.clear();
  docListeners.clear();
  winListeners.clear();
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
      if (!winListeners.has(t)) winListeners.set(t, new Set());
      winListeners.get(t)!.add(f);
    },
    removeEventListener: (t: string, f: any) => {
      if (t === "keydown") keyListeners.delete(f);
      winListeners.get(t)?.delete(f);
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
  const { ws, emitStats, setStatus, setLastError } = makeWs();
  const onLoggedOut = vi.fn();
  const onDenied = vi.fn();
  const root = createNode("root");
  const dispose = render(
    () => createComponent(App as any, { router, ws, me: opts.me ?? ADMIN_ME, onLoggedOut, onDenied }) as any,
    root,
  );
  activeDispose = dispose;
  return { root, router, ws, emitStats, setStatus, setLastError, onLoggedOut, onDenied, dispose };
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

    nav({ ns: "_", resource: "k9w-profile", name: "overview" });
    expect(captured.views.has("Profile")).toBe(true);

    nav({ ns: "default", resource: "pods", name: "p1", view: "containers" });
    expect(captured.views.has("ContainersList")).toBe(true);

    nav({ ns: "default", resource: "pods", name: "p1", view: "logs", container: "app" });
    expect(captured.views.has("LogsView")).toBe(true);

    nav({ ns: "default", resource: "deployments", name: "web", view: "logs" });
    expect(captured.views.has("Logs")).toBe(true); // MultiLogsView

    nav({ ns: "default", resource: "pods", name: "p1", view: "shell", container: "app" });
    expect(captured.views.has("ShellView")).toBe(true);

    nav({ ns: "default", resource: "pods", name: "p1", view: "edit" });
    expect(captured.views.has("Edit")).toBe(true);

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
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "k9w-profile", name: "security" });
    expect(captured.views.get("Profile").focusTarget()).toMatchObject({ block: "passkeys" });

    runCmd("sessions");
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "k9w-profile", name: "security" });
    expect(captured.views.get("Profile").focusTarget()).toMatchObject({ block: "sessions" });

    runCmd("telegram");
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "k9w-profile", name: "telegram" });

    runCmd("profile preferences");
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "k9w-profile", name: "preferences" });
    // ProfileView dialog callbacks open existing dialogs
    captured.views.get("Profile").onPassword();
    expect(captured.dialogs.has("the password dialog")).toBe(true);
    captured.dialogs.get("the password dialog").onCancel();
    captured.views.get("Profile").onTheme();
    expect(captured.dialogs.has("the theme picker")).toBe(true);
    captured.dialogs.get("the theme picker").onClose(false);
    captured.views.get("Profile").onApiKeys();
    expect(captured.dialogs.has("the API key dialog")).toBe(true);
    captured.dialogs.get("the API key dialog").onClose(false);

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

    // Dev mode refusals for :passwd, :passkeys, :sessions, :telegram, :admin; :profile opens preferences
    const runCmd = (cmd: string) => {
      press(":");
      captured.promptProps.onSubmit(cmd);
    };
    runCmd("passwd");
    expect(textOf(m.root)).toContain("dev mode has no login, so there is no password to change");
    runCmd("passkeys");
    expect(textOf(m.root)).toContain("dev mode has no login, so there are no passkeys");
    runCmd("sessions");
    expect(textOf(m.root)).toContain("dev mode has no login, so there are no sessions");
    runCmd("telegram");
    expect(textOf(m.root)).toContain("dev mode has no login, so chat pairing is unavailable");
    runCmd("admin");
    runCmd("profile");
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "k9w-profile", name: "preferences" });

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

  it("covers cluster error/recheck/unreachable polling, discovery fallback, route redirects, logout/can-i errors, filter/prompt/help/stepup/tab keys, and ws states", async () => {
    vi.useFakeTimers();

    // 1) Discovery failure + 403 forbidden clusters + env.reg before load
    const m1 = mountApp({
      path: "/ns/default/pods",
      me: { ...ADMIN_ME, mode: "dev" },
      fetchOver: {
        "/api/resources": () => new Response(JSON.stringify({ error: { code: "err", message: "disc down" } }), { status: 500 }),
        "/api/clusters": () => new Response(JSON.stringify({ error: { code: "forbidden", message: "no access" } }), { status: 403 }),
      },
    });
    await vi.advanceTimersByTimeAsync(10);
    expect(captured.env!.reg.byUrlName("pods")).toBeDefined();
    expect(m1.onDenied).toHaveBeenCalled();
    expect(textOf(m1.root)).toContain("API discovery failed");

    // Dev mode logout & :aikeys flash warnings
    captured.headerProps.onLogout();
    expect(textOf(m1.root)).toContain("dev mode has no login");
    press(":");
    captured.promptProps.onSubmit("aikeys");
    expect(textOf(m1.root)).toContain("dev mode has no accounts, so there are no personal API keys");
    m1.dispose();

    // 2) Unknown cluster recheck (1500ms) -> unreachable cluster poll (5000ms) + all redirects + logout/can-i failures + keyboard handlers
    let clusterCalls = 0;
    const rbacRes = [
      ...RESOURCES,
      { group: "rbac.authorization.k8s.io", version: "v1", resource: "clusterroles", kind: "ClusterRole", namespaced: false, verbs: ["get", "list"], shortNames: ["cr"] },
      { group: "rbac.authorization.k8s.io", version: "v1", resource: "roles", kind: "Role", namespaced: true, verbs: ["get", "list"], shortNames: [] },
    ];
    const m2 = mountApp({
      path: "/ns/_/users",
      fetchOver: {
        "/api/resources": () => new Response(JSON.stringify({ resources: rbacRes }), { status: 200 }),
        "/api/clusters": () => {
          clusterCalls++;
          const st = clusterCalls === 1 ? "unknown" : "unreachable";
          return new Response(JSON.stringify({ clusters: [{ id: "default", displayName: "Default", status: st }] }), { status: 200 });
        },
        "/api/auth/logout": () => new Response(JSON.stringify({ error: { code: "err", message: "logout fail" } }), { status: 500 }),
        "/api/cani": () => new Response(JSON.stringify({ error: { code: "err", message: "cani fail" } }), { status: 500 }),
      },
    });
    await vi.advanceTimersByTimeAsync(10);
    // /ns/_/users redirected via adminSpec
    expect(m2.router.route().resource).toBe("admin");
    // Unknown cluster recheck at 1500ms -> becomes unreachable -> 5000ms interval polls again
    await vi.advanceTimersByTimeAsync(1500);
    expect(clusterCalls).toBeGreaterThanOrEqual(2);
    const beforeUnreach = clusterCalls;
    await vi.advanceTimersByTimeAsync(5000);
    expect(clusterCalls).toBeGreaterThan(beforeUnreach);

    // Redirects: overview in non-_, pulses in _, can-i in _ and all
    m2.router.navigate({ ns: "default", resource: "overview" });
    await Promise.resolve();
    expect(m2.router.route().ns).toBe("_");
    m2.router.navigate({ ns: "_", resource: "pulses" });
    await Promise.resolve();
    expect(m2.router.route().ns).not.toBe("_");
    m2.router.navigate({ ns: "_", resource: "can-i" });
    await Promise.resolve();
    expect(m2.router.route().ns).not.toBe("_");

    // Switch namespace on can-i: "" warns, "shop" navigates
    const runCmd = (cmd: string) => {
      press(":");
      captured.promptProps.onSubmit(cmd);
    };
    runCmd("ns all");
    expect(textOf(m2.root)).toContain("rules are listed for one namespace");
    runCmd("ns shop");
    expect(m2.router.route()).toMatchObject({ ns: "shop", resource: "can-i" });

    // :can-i check error
    runCmd("can-i get pods");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(m2.root)).toContain("cannot check");

    // :ns (no arg) -> namespaces; :rbac & :rbac admin
    runCmd("ns");
    expect(m2.router.route().resource).toBe("namespaces");
    runCmd("rbac");
    expect(m2.router.route().resource).toBe("clusterroles");
    runCmd("rbac admin");
    expect(m2.router.route()).toMatchObject({ resource: "clusterroles", name: "admin", view: "rules" });

    // Sign out failure
    captured.headerProps.onLogout();
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(m2.root)).toContain("sign out failed");

    // Flash cleared on viewKey change after > 500ms
    await vi.advanceTimersByTimeAsync(600);
    m2.router.navigate({ ns: "default", resource: "pods" });
    expect(textOf(m2.root)).not.toContain("sign out failed");

    // Register a view with filter (labels: false) and panes
    const goPane = vi.fn();
    let filterVal = "";
    captured.env!.setView({
      ctxs: ["global", "nav", "table", "nsKeys"],
      helpTitle: "Pods",
      act: vi.fn(),
      filter: {
        label: "Filter",
        labels: false,
        value: () => filterVal,
        set: (v: string) => (filterVal = v),
        commit: vi.fn(),
      },
      panes: { current: () => 0, count: 2, go: goPane },
    });

    // Filter prompt "/" with -l label filter on non-label view -> clears & flashes warn
    press("/");
    expect(captured.promptProps.kind).toBe("/");
    expect(captured.promptProps.label).toBe("Filter");
    expect(captured.promptProps.initial).toBe("");
    captured.promptProps.onInput("-l app=web");
    captured.promptProps.onSubmit("-l app=web");
    expect(filterVal).toBe("");
    expect(textOf(m2.root)).toContain("label filters (-l)");

    // Command prompt ":" suggest getter
    press(":");
    expect(captured.promptProps.suggest("po")).toContain("pods");
    captured.promptProps.onCancel();

    // leavePrompt with pointerHeld=false and pointerHeld=true
    press(":");
    captured.promptProps.onLeave();
    await vi.advanceTimersByTimeAsync(10);
    press(":");
    winListeners.get("pointerdown")?.forEach((f) => f({ type: "pointerdown" }));
    captured.promptProps.onLeave();
    winListeners.get("pointerup")?.forEach((f) => f({ type: "pointerup" }));
    await vi.advanceTimersByTimeAsync(10);

    // Escape closes open prompt when target is not typing
    press(":");
    press("Escape");

    // assistKey: "a" opens AI panel, second "a" focuses AI; Tab cycles panes & focuses assistant
    const aiEl = { focus: vi.fn() };
    const origQS = document.querySelector;
    (document as any).querySelector = (s: string) => (s.includes("ai-input") ? aiEl : null);
    press("a");
    press("a");
    expect(aiEl.focus).toHaveBeenCalled();
    press("Tab");
    expect(goPane).toHaveBeenCalledWith(1);
    press("Tab", { shiftKey: true });
    expect(aiEl.focus).toHaveBeenCalledTimes(2);
    (document as any).querySelector = origQS;

    // Help open: "?" opens help, inspect getters, "g" switches to guide; reopen and press Escape
    press("?");
    expect(captured.helpProps).not.toBeNull();
    expect(captured.helpProps.title).toBe("Pods");
    expect(captured.helpProps.bindings.length).toBeGreaterThan(0);
    expect(captured.helpProps.labels).toBeUndefined();
    expect(captured.helpProps.hidden).toBeUndefined();
    expect(captured.helpProps.denied).toBeDefined();
    expect(captured.helpProps.commands).toMatchObject({ ai: true, admin: true });
    press("g");
    expect(captured.dialogs.has("the user guide")).toBe(true);
    captured.dialogs.get("the user guide").onClose();
    press("?");
    press("Escape");

    // Step-up overlay Escape cancels step-up
    (document as any).querySelector = (s: string) => (s === "[data-stepup]" ? {} : null);
    press("Escape");
    press("a");
    (document as any).querySelector = origQS;

    // WS connecting & closed states
    m2.setStatus("connecting");
    expect(textOf(m2.root)).toContain("connecting");
    m2.setStatus("closed");
    expect(textOf(m2.root)).toContain("offline, reconnecting");
    m2.setStatus("open");

    // Skip-link keyboard handler
    const skipBtn = findAll(m2.root, "button").find((b) => String(b.props.class ?? "").includes("skip-link"))!;
    const skipEnter = { key: "Enter", preventDefault: vi.fn(), stopPropagation: vi.fn() };
    skipBtn.props["on:keydown"](skipEnter);
    expect(skipEnter.preventDefault).toHaveBeenCalled();
    const skipOther = { key: "a", preventDefault: vi.fn(), stopPropagation: vi.fn() };
    skipBtn.props["on:keydown"](skipOther);
    expect(skipOther.preventDefault).not.toHaveBeenCalled();

    m2.dispose();
  });
});

describe("App chunks", () => {
  it("every lazy view and dialog loads a component", async () => {
    // App.tsx registers its chunks at import time; each loader resolves to a module with a component.
    expect(captured.loaders.length).toBeGreaterThanOrEqual(22);
    for (const l of captured.loaders) {
      const m = await l.load();
      expect(typeof m.default, l.name).toBe("function");
    }
  }, 60_000);
});

describe("App: less common routes, commands and keys", () => {
  const runCmd = (cmd: string) => {
    press(":");
    captured.promptProps.onSubmit(cmd);
  };
  const tick = () => new Promise<void>((r) => setTimeout(r, 0));

  it("route specs: pages without object views, aliases and the view an object opens on", async () => {
    const m = mountApp({ path: "/ns/default/pods" });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));
    const nav = (r: Route) => m.router.navigate(r);
    const says = (t: string) => expect(textOf(m.root)).toContain(t);

    nav({ ns: "_", resource: "admin", name: "nope" });
    says('unknown admin section "nope"');
    nav({ ns: "_", resource: "k9w-profile", name: "nope" });
    says('unknown profile section "nope"');
    nav({ ns: "_", resource: "k9w-profile" });
    await tick();
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "k9w-profile", name: "overview" });
    nav({ ns: "_", resource: "k9w-bookmarks", name: "x" });
    says("bookmarks have no object views");
    nav({ ns: "_", resource: "overview", name: "zz" });
    says("the overview has no object views");
    nav({ ns: "_", resource: "overview", name: "events", view: "yaml" });
    says("the overview has no object views");
    captured.views.delete("Overview");
    nav({ ns: "_", resource: "overview", name: "events" });
    expect(captured.views.has("Overview")).toBe(true);
    nav({ ns: "default", resource: "pulses", name: "x" });
    says("Pulses has no object views");
    for (const r of <Route[]>[
      { ns: "default", resource: "k9w-xray" },
      { ns: "default", resource: "k9w-xray", name: "pods", view: "yaml" },
      { ns: "default", resource: "k9w-xray", name: "nonsense" },
      { ns: "_", resource: "k9w-xray", name: "pods" },
    ]) {
      nav({ ns: "default", resource: "pods" });
      nav(r);
      says("open an xray with :xray");
    }
    nav({ ns: "default", resource: "can-i", view: "yaml" });
    says("can-i has no object views");
    nav({ ns: "_", resource: "portforwards", name: "x" });
    says("port forwards have no object views");

    // can-i on all namespaces goes to "default"
    nav({ ns: "_all", resource: "pods" });
    nav({ ns: "_", resource: "can-i" });
    await tick();
    expect(m.router.route()).toMatchObject({ ns: "default", resource: "can-i" });

    // a short name in the address becomes the resource's name
    nav({ ns: "default", resource: "po" });
    await tick();
    expect(m.router.route().resource).toBe("pods");

    // an object opens on its first view
    for (const [resource, ns, view] of [
      ["deployments", "default", "pods"],
      ["roles", "default", "rules"],
      ["cronjobs", "default", "jobs"],
      ["nodes", "_", "pods"],
      ["secrets", "default", "describe"],
      ["pods", "default", "containers"],
    ] as const) {
      nav({ ns, resource, name: "x" });
      await tick();
      expect(m.router.route().view, resource).toBe(view);
    }
    m.dispose();
  });

  it("an unknown address says so, and a name shared by two resources is not guessed", async () => {
    const widget = (group: string) => ({ group, version: "v1", resource: "widgets", kind: "Widget", shortNames: [], namespaced: true, verbs: ["list"] });
    const m = mountApp({
      path: "/nonsense/at/all/really",
      fetchOver: { "/api/resources": () => new Response(JSON.stringify({ resources: [...RESOURCES, widget("a.example"), widget("b.example")] }), { status: 200 }) },
    });
    await vi.waitFor(() => expect(captured.env?.reg.byUrlName("pods")).toBeDefined());
    await tick();
    expect(textOf(m.root)).toContain('k9w has no page "/nonsense/at/all/really"');
    m.router.navigate({ ns: "default", resource: "widget" });
    expect(textOf(m.root)).toContain('unknown resource "widget"');
    m.dispose();
  });

  it("commands: namespaces, clusters, rbac, xray, pulses, can-i, admin, theme and sign-out", async () => {
    let cani: unknown = { allowed: false };
    const m = mountApp({
      path: "/ns/default/pods",
      fetchOver: {
        "/api/clusters": () => new Response(JSON.stringify({ clusters: [{ id: "default", displayName: "Default", status: "ok" }, { id: "c2", displayName: "Staging", status: "ok" }] }), { status: 200 }),
        "/api/cani": () => new Response(JSON.stringify(cani), { status: 200 }),
      },
    });
    // Before discovery answers, navigation commands like Overview still work immediately.
    captured.headerProps.onOverview();
    expect(m.router.route().resource).toBe("overview");
    m.router.navigate({ ns: "default", resource: "pods" });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));
    const route = () => m.router.route();
    const says = (t: string) => expect(textOf(m.root)).toContain(t);

    runCmd("   ");
    expect(route()).toMatchObject({ ns: "default", resource: "pods" });
    runCmd("pods shop");
    expect(route()).toMatchObject({ ns: "shop", resource: "pods" });
    runCmd("pods all");
    expect(route()).toMatchObject({ ns: "_all", resource: "pods" });
    runCmd("nodes");
    expect(route()).toMatchObject({ ns: "_", resource: "nodes" });

    // A namespace switch keeps the page where it can
    runCmd("pulses");
    runCmd("ns shop");
    expect(route()).toMatchObject({ ns: "shop", resource: "pulses" });
    runCmd("nodes");
    runCmd("ns shop");
    expect(route()).toMatchObject({ ns: "shop", resource: "pods" });
    runCmd("xray deploy");
    runCmd("ns all");
    expect(route()).toMatchObject({ ns: "_all", resource: "k9w-xray", name: "deployments" });
    runCmd("ns shop");
    expect(route()).toMatchObject({ ns: "shop", resource: "k9w-xray", name: "deployments" });
    runCmd("pods");
    runCmd("ns all");
    expect(route()).toMatchObject({ ns: "_all", resource: "pods" });
    runCmd("xray pods shop");
    expect(route()).toMatchObject({ ns: "shop", resource: "k9w-xray", name: "pods" });
    runCmd("xray pods all");
    expect(route()).toMatchObject({ ns: "_all", resource: "k9w-xray", name: "pods" });
    runCmd("pulses shop");
    expect(route()).toMatchObject({ ns: "shop", resource: "pulses" });
    runCmd("pulses all");
    expect(route()).toMatchObject({ ns: "_all", resource: "pulses" });

    // can-i: from all namespaces the rules are of "default"; an account; a namespace switch keeps it
    runCmd("can-i");
    expect(route()).toMatchObject({ ns: "default", resource: "can-i" });
    runCmd("can-i --as bob");
    expect(route()).toMatchObject({ ns: "default", resource: "can-i", name: "bob" });
    runCmd("ns shop");
    expect(route()).toMatchObject({ ns: "shop", resource: "can-i", name: "bob" });
    runCmd("can-i get pods p1");
    await vi.waitFor(() => says("no - you: get pods p1 in shop"));
    cani = { allowed: true };
    runCmd("can-i list widgetz -A");
    await vi.waitFor(() => says("yes - you: list widgetz in all namespaces"));

    // rbac: a role of a namespace opens its rules on top of the list
    runCmd("rbac default/r1");
    expect(route()).toMatchObject({ ns: "default", resource: "roles", name: "r1", view: "rules" });

    // clusters by id, by display name, and when the list cannot be read
    runCmd("ctx staging");
    await vi.waitFor(() => expect(route().cluster).toBe("c2"));
    runCmd("ctx nowhere");
    await vi.waitFor(() => says('unknown cluster "nowhere"'));

    // admin twice: the second replaces the entry
    runCmd("admin");
    expect(route().resource).toBe("admin");
    runCmd("admin audit");
    expect(route()).toMatchObject({ resource: "admin", name: "audit" });

    runCmd("theme auto dracula solarized-light");
    says("theme:");

    runCmd("logout-all");
    await vi.waitFor(() => expect(m.onLoggedOut).toHaveBeenCalled());
    m.dispose();
  });

  it(":ctx falls back to the clusters it knows, or to none", async () => {
    let fail = false;
    const m = mountApp({
      fetchOver: {
        "/api/clusters": () =>
          fail
            ? new Response(JSON.stringify({ error: { code: "boom", message: "down" } }), { status: 500 })
            : new Response(JSON.stringify({ clusters: [{ id: "default", displayName: "Default", status: "ok" }, { id: "prod", displayName: "Prod", status: "ok" }] }), { status: 200 }),
      },
    });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));
    await vi.waitFor(() => expect(captured.headerProps.cluster?.id).toBe("default"));
    fail = true;
    runCmd("ctx prod");
    await vi.waitFor(() => expect(m.router.route().cluster).toBe("prod"));
    m.dispose();

    const n = mountApp({ fetchOver: { "/api/clusters": () => new Response(JSON.stringify({ error: { code: "boom", message: "down" } }), { status: 500 }) } });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));
    expect(n.onDenied).not.toHaveBeenCalled();
    press(":");
    expect(captured.promptProps.suggest("ctx ")).toEqual([]); // no clusters known
    captured.promptProps.onCancel();
    runCmd("ctx prod");
    await vi.waitFor(() => expect(textOf(n.root)).toContain('unknown cluster "prod"'));
    n.dispose();
  });

  it(":xray of a resource served cluster-wide does nothing", async () => {
    const res = RESOURCES.map((r) => (r.resource === "deployments" ? { ...r, namespaced: false } : r));
    const m = mountApp({ fetchOver: { "/api/resources": () => new Response(JSON.stringify({ resources: res }), { status: 200 }) } });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));
    runCmd("xray deploy");
    expect(m.router.route()).toMatchObject({ ns: "default", resource: "pods" });
    m.dispose();
  });

  it("keys: who else has them, help to the guide, Tab into the assistant, and the prompt's edges", async () => {
    vi.useFakeTimers();
    const m = mountApp({ path: "/ns/default/pods" });
    // Before discovery answers, global keys (":", "?", "!") still work so the UI never freezes.
    press(":");
    expect(captured.promptProps).not.toBeNull();
    captured.promptProps.onCancel();
    captured.headerProps.onDiag();
    expect(captured.dialogs.has("the diagnostic panel")).toBe(true);
    captured.dialogs.get("the diagnostic panel").onClose();
    await vi.advanceTimersByTimeAsync(10);
    expect(captured.views.has("ResourceList")).toBe(true);

    const act = vi.fn();
    let fv: string | undefined;
    const go = vi.fn();
    let cur = 0;
    const handle = {
      ctxs: ["global", "nav", "table", "res", "nsKeys"] as const,
      labels: {},
      act,
      filter: { value: () => fv as string, set: (v: string) => (fv = v), label: "rows", labels: false },
      panes: { count: 2, current: () => cur, go },
      numHints: [{ key: "0", label: "zero", num: true, press: "0", active: false }],
    };
    captured.env!.setView(handle as any);
    expect(captured.headerProps.nsHints).toEqual(handle.numHints);

    // a key another part of the page has already taken, or that belongs to an open dialog, picker or dropdown
    press("j", { defaultPrevented: true });
    const origQS = document.querySelector;
    for (const sel of ["[data-modal]", "[data-popup]"]) {
      (document as any).querySelector = (s: string) => (s === sel ? {} : null);
      press("j");
      (document as any).querySelector = origQS;
    }
    runCmd("theme");
    press("j");
    captured.dialogs.get("the theme picker").onClose(false);
    runCmd("ctx");
    press("j");
    captured.dialogs.get("the cluster picker").onClose();
    runCmd("guide");
    press("j");
    captured.dialogs.get("the user guide").onClose();
    expect(act).not.toHaveBeenCalled();
    press("j");
    expect(act).toHaveBeenCalledTimes(1);
    // "!" opens the diagnostic
    press("!");
    expect(captured.dialogs.has("the diagnostic panel")).toBe(true);
    captured.dialogs.get("the diagnostic panel").onClose();

    // help: Ctrl-g is not "to the guide"; g is, with a view that has no title
    press("?");
    expect(captured.helpProps.title).toBe("");
    press("g", { ctrlKey: true });
    expect(captured.helpProps).not.toBeNull();
    press("g");
    expect(captured.dialogs.has("the user guide")).toBe(true);
    expect(captured.dialogs.get("the user guide").from).toEqual({ title: "", ctxs: expect.any(Array) });
    captured.dialogs.get("the user guide").onClose();

    // the "/" prompt starts from an unset filter as empty, with the view's label; leaving it closes it
    press("/");
    expect(captured.promptProps.initial).toBe("");
    expect(captured.promptProps.label).toBe("rows");
    captured.promptProps.onInput("web");
    captured.promptProps.onLeave();
    await vi.advanceTimersByTimeAsync(0);
    expect(fv).toBe("web"); // not cancelled
    // a leave scheduled for a prompt that is already gone does nothing
    press(":");
    captured.promptProps.onLeave();
    captured.promptProps.onSubmit("");
    await vi.advanceTimersByTimeAsync(0);
    // a label filter on a view without label filters is dropped
    press("/");
    captured.promptProps.onInput("-l a=b");
    captured.promptProps.onSubmit("-l a=b");
    expect(fv).toBe("");
    expect(textOf(m.root)).toContain("label filters (-l) work on lists of Kubernetes resources only");
    press("/");
    captured.promptProps.onInput("-l ==");
    captured.promptProps.onSubmit("-l ==");
    expect(fv).toBe("");
    // a view that dropped its filter while the prompt was open
    press("/");
    captured.env!.setView({ ...handle, filter: undefined } as any);
    captured.promptProps.onSubmit("x");
    captured.env!.setView(handle as any);

    // Tab with the assistant docked goes to its input, or to its root when the input is not there yet
    runCmd("ai");
    expect(captured.dialogs.get("AiHost").mode).toBe("panel");
    captured.dialogs.get("AiHost").onToggleSize(); // panel -> full
    captured.dialogs.get("AiHost").onToggleSize(); // full -> panel
    const root = { focus: vi.fn() };
    (document as any).querySelector = (s: string) => (s === ".ai-root" ? root : null);
    cur = 1;
    press("Tab");
    expect(root.focus).toHaveBeenCalled();
    cur = 0;
    press("Tab");
    expect(go).toHaveBeenCalledWith(1);
    (document as any).querySelector = origQS;
    // back from the assistant into the view's panes
    captured.dialogs.get("AiHost").onFocusView(1);
    expect(go).toHaveBeenLastCalledWith(0);
    // the assistant with the keyboard: its own keys and the navigation keys are not the view's
    captured.dialogs.get("AiHost").onFocusChange(true);
    act.mockClear();
    press("j");
    press("y");
    expect(act).not.toHaveBeenCalled();
    captured.dialogs.get("AiHost").onFocusChange(false);
    expect(captured.dialogs.get("AiHost").ns()).toBe("default");
    m.router.navigate({ ns: "_all", resource: "pods" });
    expect(captured.dialogs.get("AiHost").ns()).toBe("");

    // no view: keys go nowhere
    captured.env!.setView(null);
    press("j");
    m.dispose();
  });

  it("status line, toolbar and header extras", async () => {
    const reload = vi.fn();
    const m = mountApp({ path: "/ns/default/pods", me: { ...ADMIN_ME, clusterId: undefined } });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));
    (window as any).location.reload = reload;

    m.setLastError("socket refused");
    expect(textOf(m.root)).toContain("socket refused");

    const { noteServerVersion } = await import("./version");
    noteServerVersion("2.0.0", "1.0.0");
    const note = findAll(m.root, "button").find((b) => String(b.props.class) === "update-note")!;
    const md = { preventDefault: vi.fn() };
    note.props.onMouseDown(md);
    expect(md.preventDefault).toHaveBeenCalled();
    note.props.onClick();
    expect(reload).toHaveBeenCalledTimes(1);

    // toolbar: a press keeps the focus where it is; Admin and Assistant buttons
    const tool = (label: string) => findAll(m.root, "button").find((b) => String(b.props.class) === "tool" && textOf(b).trim() === label);
    const md2 = { preventDefault: vi.fn() };
    tool("Theme")!.props.onMouseDown(md2);
    expect(md2.preventDefault).toHaveBeenCalled();
    tool("Admin")!.props.onClick();
    expect(m.router.route().resource).toBe("admin");
    tool("Assistant")!.props.onClick();
    expect(captured.dialogs.has("AiHost")).toBe(true);
    // :aikeys closed with a change refreshes the model list of the loaded assistant
    runCmd("aikeys");
    captured.dialogs.get("the API key dialog").onClose(true);
    tool("Assistant")!.props.onClick(); // closes it

    // header: clusters and profile; toolbar Profile button
    captured.headerProps.onCluster();
    expect(captured.dialogs.has("the cluster picker")).toBe(true);
    captured.dialogs.get("the cluster picker").onClose();
    captured.headerProps.onProfile();
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "k9w-profile", name: "overview" });
    tool("Profile")!.props.onClick();
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "k9w-profile", name: "overview" });

    // the assistant fails to load: reload is offered
    captured.throwAi = true;
    runCmd("ai");
    const reloadBtn = findAll(m.root, "button").find((b) => textOf(b).trim() === "reload")!;
    reloadBtn.props.onClick();
    expect(reload).toHaveBeenCalledTimes(2);

    // Esc goes back when there is somewhere to go
    m.router.navigate({ ns: "default", resource: "pods", name: "p1", view: "describe" }, { child: true });
    captured.env!.back(); // the history goes back (popstate restores the list): no "top level" message
    expect(textOf(m.root)).not.toContain("top level");
    m.dispose();

    // no assistant: no button
    const n = mountApp({ me: { ...ADMIN_ME, ai: { enabled: false, configured: false } } });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));
    expect(findAll(n.root, "button").some((b) => textOf(b).trim() === "Assistant")).toBe(false);
    n.dispose();
  });

  it("namespaces that do not exist, features of a newer /api/me, and the cluster poll", async () => {
    vi.useFakeTimers();
    let clusterCalls = 0;
    const m = mountApp({
      path: "/ns/default/pods",
      fetchOver: {
        "/api/me": () => new Response(JSON.stringify({ ...ADMIN_ME, features: { ...ADMIN_ME.features, readOnly: true } }), { status: 200 }),
        "/api/clusters": () => {
          clusterCalls++;
          return new Response(JSON.stringify({ clusters: [{ id: "default", displayName: "Default", status: "ok" }] }), { status: 200 });
        },
      },
    });
    await vi.advanceTimersByTimeAsync(10);
    const before = clusterCalls;
    await vi.advanceTimersByTimeAsync(30_000);
    expect(clusterCalls).toBe(before + 1);

    m.router.navigate({ ns: "ghost", resource: "pods" });
    await vi.advanceTimersByTimeAsync(10);
    expect(captured.env!.missingNs?.()).toBe("ghost");
    m.router.navigate({ ns: "ghost", resource: "deployments" });
    await vi.advanceTimersByTimeAsync(10);
    expect(captured.env!.missingNs?.()).toBe("ghost");

    const { getMe } = await import("./api");
    await getMe();
    expect(captured.env!.me.features.readOnly).toBe(true);
    m.dispose();
  });

  it("a namespace-scoped user already in its namespace stays there", async () => {
    const me: Me = { ...ADMIN_ME, superAdmin: false, groups: [], access: { role: "editor", all: false, namespaces: ["team-a"] } };
    const m = mountApp({ path: "/ns/team-a/pods", me });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));
    expect(m.router.route().ns).toBe("team-a");
    m.dispose();
  });

  it("a namespace list that cannot be read claims nothing; a refused move skips the role's rules", async () => {
    const m = mountApp({ fetchOver: { "/api/namespaces": () => new Response(JSON.stringify({ error: { code: "x", message: "no" } }), { status: 500 }) } });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));
    press(":"); // its namespace suggestions are not read: none
    expect(captured.promptProps.suggest("ns gh")).toEqual([]);
    captured.promptProps.onCancel();
    m.router.navigate({ ns: "ghost", resource: "pods" });
    await new Promise<void>((r) => setTimeout(r, 0));
    expect(captured.env!.missingNs?.()).toBeUndefined();

    // a view with unsaved edits refuses to be left
    const off = m.router.setGuard(() => false);
    runCmd("rbac default/r1");
    expect(m.router.route()).toMatchObject({ ns: "ghost", resource: "pods" });
    off();
    m.dispose();
  });

  it("renders every flash level in the floating stack outside the status line", async () => {
    const m = mountApp();
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));
    const stack = findAll(m.root, "div").find((d) => d.props.class === "toast-stack")!;
    const status = findAll(m.root, "div").find((d) => d.props.class === "status-line")!;
    for (const level of ["info", "ok", "warn", "err"] as const) {
      captured.env!.flash("test notification", level);
      expect(textOf(stack)).toContain("test notification");
      expect(textOf(status)).not.toContain("test notification");
      const dismiss = findAll(stack, "button").find((b) => b.props.class === "flash-dismiss")!;
      dismiss.props.onClick();
      expect(textOf(stack)).not.toContain("test notification");
    }
    m.dispose();
  });

  it("opens and closes full flash dialogs for notices and socket errors", async () => {
    const m = mountApp();
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));

    // Notice flash: click expands, non-Escape ignores, Escape closes
    captured.env!.flash("a very long status notice");
    const flashEl = findAll(m.root, "span").find((s) => String(s.props.class ?? "").includes("flash-info"))!;
    const md1 = { preventDefault: vi.fn() };
    flashEl.props.onMouseDown(md1);
    expect(md1.preventDefault).toHaveBeenCalledTimes(1);
    flashEl.props.onClick();
    expect(findAll(m.root, "div").some((d) => String(d.props.class ?? "").includes("flash-full"))).toBe(true);

    const stopImm = vi.fn();
    press("a", { stopImmediatePropagation: stopImm });
    expect(findAll(m.root, "div").some((d) => String(d.props.class ?? "").includes("flash-full"))).toBe(true);
    const esc = press("Escape", { stopImmediatePropagation: stopImm });
    expect(esc.preventDefault).toHaveBeenCalled();
    expect(stopImm).toHaveBeenCalledTimes(1);
    expect(findAll(m.root, "div").some((d) => String(d.props.class ?? "").includes("flash-full"))).toBe(false);

    // Warning flash has an explicit dismiss button that clears the toast without opening flash-full
    captured.env!.flash("something needs attention", "warn");
    const dismissBtn = findAll(m.root, "button").find((b) => String(b.props.class ?? "").includes("flash-dismiss"))!;
    expect(dismissBtn).toBeDefined();
    const stopProp = vi.fn();
    dismissBtn.props.onClick({ stopPropagation: stopProp });
    expect(stopProp).toHaveBeenCalledTimes(1);
    expect(findAll(m.root, "span").some((s) => String(s.props.class ?? "").includes("flash-warn"))).toBe(false);
    expect(findAll(m.root, "div").some((d) => String(d.props.class ?? "").includes("flash-full"))).toBe(false);

    // Socket error flash: click expands, click on dialog closes
    m.setLastError("websocket broken");
    const errEl = findAll(m.root, "span").find((s) => String(s.props.class ?? "").includes("flash-err"))!;
    const md2 = { preventDefault: vi.fn() };
    errEl.props.onMouseDown(md2);
    expect(md2.preventDefault).toHaveBeenCalledTimes(1);
    errEl.props.onClick();
    const fullDlg = findAll(m.root, "div").find((d) => String(d.props.class ?? "").includes("flash-full"))!;
    const md3 = { preventDefault: vi.fn() };
    fullDlg.props.onMouseDown(md3);
    expect(md3.preventDefault).toHaveBeenCalledTimes(1);
    fullDlg.props.onClick();
    expect(findAll(m.root, "div").some((d) => String(d.props.class ?? "").includes("flash-full"))).toBe(false);
    m.dispose();
  });

  it("handles right-sizing commands/routes and object change history routes", async () => {
    const me: Me = { ...ADMIN_ME, clusterId: "rs-cluster", features: { ...ADMIN_ME.features, rightsizing: true } };
    const m = mountApp({ me });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));

    // :rightsizing (all ns), :rightsizing all, :rightsizing shop
    runCmd("rightsizing");
    expect(m.router.route()).toMatchObject({ ns: "_all", resource: "rightsizing" });
    expect(captured.views.has("Right-sizing")).toBe(true);

    runCmd("rightsizing all");
    expect(m.router.route()).toMatchObject({ ns: "_all", resource: "rightsizing" });

    runCmd("rightsizing shop");
    expect(m.router.route()).toMatchObject({ ns: "shop", resource: "rightsizing" });

    // Cluster-scoped rightsizing redirects to lastNs ("shop")
    m.router.navigate({ ns: "_", resource: "rightsizing" });
    await Promise.resolve();
    expect(m.router.route()).toMatchObject({ ns: "shop", resource: "rightsizing" });

    // Right-sizing with an object name shows an error banner
    m.router.navigate({ ns: "default", resource: "rightsizing", name: "web" });
    expect(textOf(m.root)).toContain("right-sizing has no object views");

    // Change history on a recorded resource (deployments) mounts ChangeHistory; on pods shows error
    m.router.navigate({ ns: "default", resource: "deployments", name: "web", view: "changes" });
    expect(captured.views.has("Change history")).toBe(true);

    m.router.navigate({ ns: "default", resource: "pods", name: "p1", view: "changes" });
    expect(textOf(m.root)).toContain("no change history is recorded for pods");
    m.dispose();
  });

  it("retains a snapshot of the previous screen while loading and clears it after RETAIN_MAX_MS", async () => {
    vi.useFakeTimers();
    const fakeNode = { tag: "div" };
    captured.restoreScrolls.mockClear();
    captured.snap = (_host, skip) => {
      // Exercise both branches of the skip predicate
      expect(skip({ classList: { contains: (c: string) => c === "view-retained" } } as any)).toBe(true);
      expect(skip({ classList: { contains: (c: string) => c === "view-spin" } } as any)).toBe(true);
      expect(skip({ classList: { contains: () => false } } as any)).toBe(false);
      return { nodes: [fakeNode], scrolls: [[0, 12, 0]] };
    };
    const m = mountApp();
    await vi.advanceTimersByTimeAsync(10);
    // Keep viewsLoading() > 0 during the route switch so kept() stays rendered until timeout
    const root2 = createNode("root");
    const stopLoad = render(() => {
      trackViewLoading(() => true);
      return createNode("span");
    }, root2);

    m.router.navigate({ ns: "default", resource: "deployments" });
    const retained = findAll(m.root, "div").find((d) => d.props.class === "view-retained")! as any;
    expect(retained).toBeDefined();
    expect(retained.appendChild).toHaveBeenCalledWith(fakeNode);
    expect(captured.restoreScrolls).toHaveBeenCalledWith([fakeNode], [[0, 12, 0]]);

    vi.advanceTimersByTime(RETAIN_MAX_MS);
    expect(findAll(m.root, "div").some((d) => d.props.class === "view-retained")).toBe(false);

    stopLoad();
    captured.snap = null;
    m.dispose();
  });

  it("opens the row context menu, runs its actions, blocks keys while open, and keeps fallback completions before discovery", async () => {
    vi.useFakeTimers();
    // Before /api/resources resolves: openRowMenu with no view returns early, while Prompt offers fallback completions.
    const mWait = mountApp({
      fetchOver: { "/api/resources": () => new Promise<Response>(() => {}) as any },
    });
    captured.ctxMenu = null;
    openRowMenu({ x: 5, y: 5 });
    expect(captured.ctxMenu).toBeNull();
    captured.env!.setView({ ctxs: ["global"], helpTitle: "Wait", act: () => {} });
    press(":");
    expect(captured.promptProps.suggest("po")).toContain("pods");
    captured.promptProps.onCancel();
    mWait.dispose();

    const m = mountApp();
    await vi.advanceTimersByTimeAsync(10);
    const gridFocus = vi.fn();
    let ctxOpen = false;
    (document as any).getElementById = (id: string) => (id === "main-grid" ? { focus: gridFocus } : null);
    (document as any).querySelector = (sel: string) => (sel === "[data-ctxmenu]" && ctxOpen ? {} : null);

    // Keys are ignored while [data-ctxmenu] is present
    ctxOpen = true;
    const blocked = press(":");
    expect(blocked.preventDefault).not.toHaveBeenCalled();
    ctxOpen = false;

    // Row menu with selection + delete/kill actions (and without hidden)
    const act = vi.fn();
    captured.env!.setView({
      ctxs: ["global", "nav", "table", "res", "delete", "kill"],
      helpTitle: "Pods",
      selection: () => ({ key: "k1", ns: "default", name: "pod-1" }),
      act,
    });
    openRowMenu({ x: 10, y: 20 });
    const menu1 = captured.ctxMenu as { title: string; items: { label: string; key?: string; danger?: boolean; run: () => void }[] } | null;
    expect(menu1?.title).toBe("pod-1");
    const delItem = menu1!.items.find((i) => i.danger);
    expect(delItem).toBeDefined();
    delItem!.run();
    expect(gridFocus).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(10);
    expect(act).toHaveBeenCalled();

    // Row menu without selection falls back to helpTitle and respects hidden
    captured.env!.setView({
      ctxs: ["global", "nav", "table", "res", "delete"],
      helpTitle: "PodsFallback",
      hidden: ["delete"],
      act,
    });
    openRowMenu({ x: 1, y: 2 });
    const menu2 = captured.ctxMenu as { title: string; items: { label: string; key?: string; info?: string; danger?: boolean; run: () => void }[] } | null;
    expect(menu2?.title).toBe("PodsFallback");
    expect(menu2!.items.some((i) => i.danger)).toBe(false);

    // Row menu for Clusters forwards per-action info and marks clusterDelete dangerous
    captured.env!.setView({
      ctxs: ["global", "nav", "table", "clusters"],
      labels: { select: "Open" },
      infos: { select: "Open this cluster." },
      helpTitle: "Clusters",
      act,
    });
    openRowMenu({ x: 3, y: 4 });
    const menu3 = captured.ctxMenu as { title: string; items: { label: string; key?: string; info?: string; danger?: boolean; run: () => void }[] } | null;
    expect(menu3!.items[0]).toMatchObject({ label: "Open", key: "enter", info: "Open this cluster." });
    expect(menu3!.items.find((i) => i.label === "Delete")).toMatchObject({ key: "ctrl-d", danger: true });
    expect(menu3!.items.every((i) => !!i.info)).toBe(true);

    // Full-screen AI mode: global filter key hits aiView.act no-op, and super-admin onAdminAI navigates to admin/ai
    runCmd("ai");
    captured.dialogs.get("AiHost").onAdminAI?.();
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "admin", name: "ai" });
    m.router.navigate({ ns: "default", resource: "pods" });
    captured.dialogs.get("AiHost").onMode?.("full");
    press("/");

    // [data-menu] blocks app keys when help is closed; Toolbar "? Help" opens Help directly
    (document as any).querySelector = (sel: string) => (sel === "[data-menu]" ? {} : null);
    captured.helpProps = null;
    press("?");
    expect(captured.helpProps).toBeNull();
    (document as any).querySelector = () => null;
    const helpBtn = findAll(m.root, "button").find((b) => textOf(b).includes("? Help"))!;
    helpBtn.props.onClick();
    expect(captured.helpProps).not.toBeNull();
    captured.helpProps.onClose();

    // openNsPicker opens NsPicker, switches namespace on pick, and closes on onClose
    captured.env!.openNsPicker?.();
    await vi.waitFor(() => expect(captured.dialogs.has("the namespace picker")).toBe(true));
    captured.dialogs.get("the namespace picker").onPick("shop");
    expect(m.router.route()).toMatchObject({ ns: "shop" });

    captured.env!.openNsPicker?.();
    await vi.waitFor(() => expect(textOf(m.root)).toContain("STUB:the namespace picker"));
    captured.dialogs.get("the namespace picker").onClose();
    expect(textOf(m.root)).not.toContain("STUB:the namespace picker");

    // Deep-linked URL steps up gracefully instead of dead-ending at top level
    m.router.navigate({ ns: "shop", resource: "pods", name: "p1", view: "yaml" });
    (m.router.loc() as any).stack.length = 0;
    captured.env!.back();
    expect(m.router.route()).toMatchObject({ ns: "shop", resource: "pods", name: "p1" });
    captured.env!.back();
    expect(m.router.route()).toMatchObject({ ns: "shop", resource: "pods" });

    // Deep-linked breadcrumb clicks navigate up hierarchy for admin, object view, and object-without-view routes
    const clickCrumb = (idx: number) =>
      findAll(m.root, "button").filter((b) => String(b.props.class ?? "").includes("crumb"))[idx]!.props.onClick();

    m.router.navigate({ ns: "_", resource: "admin", name: "ai" });
    (m.router.loc() as any).stack.length = 0;
    clickCrumb(0);
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "admin", name: "users" });

    m.router.navigate({ ns: "_", resource: "k9w-profile", name: "security" });
    (m.router.loc() as any).stack.length = 0;
    clickCrumb(0);
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "k9w-profile", name: "overview" });

    m.router.navigate({ ns: "shop", resource: "pods", name: "p1", view: "logs", container: "app" });
    (m.router.loc() as any).stack.length = 0;
    clickCrumb(0);
    expect(m.router.route()).toMatchObject({ ns: "shop", resource: "pods", name: "p1" });
    expect(m.router.route().view).toBeUndefined();

    m.router.navigate({ ns: "shop", resource: "pods", name: "p1", view: "logs", container: "app" });
    (m.router.loc() as any).stack.length = 0;
    clickCrumb(1);
    expect(m.router.route()).toMatchObject({ ns: "shop", resource: "pods" });
    expect(m.router.route().name).toBeUndefined();

    m.dispose();
  });

  it("shows disabled messages for right-sizing/port-forwarding and handles restricted or failing namespace picker", async () => {
    const me: Me = {
      ...ADMIN_ME,
      clusterId: "no-feat-cluster",
      features: { ...ADMIN_ME.features, rightsizing: false, portForward: false },
      access: { role: "viewer", all: false, namespaces: ["team-a", "team-b"] },
    };
    const m = mountApp({
      me,
      fetchOver: { "/api/namespaces": () => new Response("{}", { status: 500 }) },
    });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));

    m.router.navigate({ ns: "default", resource: "rightsizing" });
    expect(textOf(m.root)).toContain("right-sizing is disabled");

    m.router.navigate({ ns: "_", resource: "portforwards" });
    expect(textOf(m.root)).toContain("port forwarding is disabled");

    // Restricted access uses allowed namespaces without fetching
    captured.env!.openNsPicker?.();
    await vi.waitFor(() => expect(captured.dialogs.has("the namespace picker")).toBe(true));
    expect(captured.dialogs.get("the namespace picker").names).toEqual(["team-a", "team-b"]);
    captured.dialogs.get("the namespace picker").onClose();

    // Unrestricted access when /api/namespaces fails passes null to NsPicker
    const m2 = mountApp({
      me: ADMIN_ME,
      fetchOver: { "/api/namespaces": () => new Response("{}", { status: 500 }) },
    });
    await vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));
    captured.env!.openNsPicker?.();
    await vi.waitFor(() => expect(captured.dialogs.get("the namespace picker")?.names).toBeNull());
    captured.dialogs.get("the namespace picker").onClose();
    m2.dispose();
  });
});

describe("App shell: newer areas", () => {
  const runCmd = (cmd: string) => {
    press(":");
    captured.promptProps.onSubmit(cmd);
  };
  const json = (body: unknown, status = 200) => () => new Response(JSON.stringify(body), { status });
  const ready = () => vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));
  const flashes = (m: { root: any }) => textOf(findAll(m.root, "div").find((d) => d.props.class === "toast-stack")!);

  it("opens the terminals, traffic map and alerts by command and keeps their addresses canonical", async () => {
    const me: Me = { ...ADMIN_ME, clusterId: "tm", features: { ...ADMIN_ME.features, trafficmap: true } };
    const m = mountApp({ me });
    await ready();

    runCmd("term");
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "k9w-terminals" });
    expect(captured.views.has("Terminals")).toBe(true);
    runCmd("term");
    m.router.navigate({ ns: "shop", resource: "k9w-terminals" });
    await Promise.resolve();
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "k9w-terminals" });
    m.router.navigate({ ns: "_", resource: "k9w-terminals", name: "t1" });
    expect(textOf(m.root)).toContain("the terminals have no object views");

    runCmd("traffic");
    expect(m.router.route()).toMatchObject({ ns: "_all", resource: "traffic" });
    expect(captured.views.has("Traffic")).toBe(true);
    runCmd("traffic shop");
    expect(m.router.route()).toMatchObject({ ns: "shop", resource: "traffic" });
    m.router.navigate({ ns: "_", resource: "traffic" });
    await Promise.resolve();
    expect(m.router.route()).toMatchObject({ ns: "shop", resource: "traffic" });
    m.router.navigate({ ns: "shop", resource: "traffic", name: "x" });
    expect(textOf(m.root)).toContain("traffic map has no object views");
    captured.views.delete("Traffic");
    m.router.navigate({ ns: "shop", resource: "deployments", name: "web", view: "traffic" });
    expect(captured.views.get("Traffic")?.focusRes?.resource).toBe("deployments");
    m.router.navigate({ ns: "shop", resource: "pods", name: "p", view: "traffic" });
    expect(textOf(m.root)).toContain("no traffic map focus for pods");

    runCmd("alerts");
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "k9w-alerts" });
    expect(captured.views.has("Alerts")).toBe(true);
    m.router.navigate({ ns: "shop", resource: "k9w-alerts" });
    await Promise.resolve();
    expect(m.router.route()).toMatchObject({ ns: "_", resource: "k9w-alerts" });
    m.router.navigate({ ns: "_", resource: "k9w-alerts", name: "a" });
    expect(textOf(m.root)).toContain("the alerts have no object views");

    runCmd("activity");
    expect(m.router.route()).toMatchObject({ resource: "k9w-profile", name: "activity" });
    m.router.navigate({ ns: "default", resource: "pods", name: "p", view: "debug" });
    expect(captured.views.has("ShellView")).toBe(true);
    m.router.navigate({ ns: "default", resource: "deployments", name: "web", view: "debug" });
    expect(textOf(m.root)).toContain("debug exists only for pods and nodes");
    m.dispose();
  });

  it("gates :security by features.security and super-admin / cluster admin rights", async () => {
    const secMe: Me = { ...ADMIN_ME, clusterId: "sec-ok", features: { ...ADMIN_ME.features, security: true } };
    const sm = mountApp({ me: secMe });
    await ready();
    expect(textOf(findAll(sm.root, "nav").find((n) => n.props.class === "toolbar")!)).toContain("Security");
    runCmd("security");
    expect(sm.router.route()).toMatchObject({ ns: "_", resource: "security" });
    expect(captured.views.has("Security")).toBe(true);
    sm.router.navigate({ ns: "shop", resource: "security" });
    await Promise.resolve();
    expect(sm.router.route()).toMatchObject({ ns: "_", resource: "security" });
    sm.router.navigate({ ns: "_", resource: "security", name: "x" });
    expect(textOf(sm.root)).toContain("security check has no object views");
    sm.dispose();

    const viewerMe: Me = {
      ...ADMIN_ME,
      clusterId: "sec-ro",
      groups: ["k9w:viewer"],
      superAdmin: false,
      adminClusters: [],
      access: { role: "viewer", all: true, namespaces: [] },
      features: { ...ADMIN_ME.features, security: true },
    };
    const vm = mountApp({ me: viewerMe });
    await ready();
    expect(textOf(findAll(vm.root, "nav").find((n) => n.props.class === "toolbar")!)).not.toContain("Security");
    vm.router.navigate({ ns: "_", resource: "security" });
    expect(textOf(vm.root)).toContain("k9w:super-admin and k9w cluster admins");
    vm.dispose();
  });

  it("says the traffic map is off, and refuses activity in dev mode and the assistant without the right", async () => {
    const me: Me = { ...ADMIN_ME, mode: "dev", clusterId: "noai", features: { ...ADMIN_ME.features, ai: false } };
    const m = mountApp({ me });
    await ready();
    m.router.navigate({ ns: "shop", resource: "traffic" });
    expect(textOf(m.root)).toContain("traffic map is disabled");
    m.router.navigate({ ns: "shop", resource: "deployments", name: "web", view: "traffic" });
    expect(textOf(m.root)).toContain("traffic map is disabled");
    m.router.navigate({ ns: "default", resource: "pods" });
    runCmd("activity");
    expect(flashes(m)).toContain("no account activity log");
    captured.env!.askAi!("why is it down?");
    expect(flashes(m)).toContain("the assistant is off for this account");
    setLinkedConv("abc");
    expect(flashes(m)).toContain("the link opens a conversation with the assistant");
    expect(linkedConv()).toBe("");
    m.dispose();
  });

  it("opens the assistant on a question, then focuses it", async () => {
    const m = mountApp();
    await ready();
    captured.env!.askAi!("why is it down?");
    await vi.waitFor(() => expect(captured.dialogs.has("AiHost")).toBe(true));
    const focus = vi.fn();
    (document as any).querySelector = (q: string) => (q.includes(".ai-input") ? { focus } : null);
    captured.env!.askAi!("and now?");
    expect(focus).toHaveBeenCalledWith({ preventScroll: true });
    m.dispose();
  });

  it("opens the conversation of a link, and says when it is gone", async () => {
    const m = mountApp({ fetchOver: { "/api/ai/conversations/gone": json({ error: { code: "not_found", message: "no" } }, 404) } });
    await ready();
    setLinkedConv("gone");
    await vi.waitFor(() => expect(flashes(m)).toContain("conversation not found"), { timeout: 10_000 });
    m.dispose();
  });

  it("reads the clusters again when the tab returns and when an administrator changes them", async () => {
    let calls = 0;
    const m = mountApp({
      fetchOver: {
        "/api/clusters": () => {
          calls++;
          return new Response(JSON.stringify({ clusters: [] }), { status: 200 });
        },
      },
    });
    await ready();
    const visible = () => [...(docListeners.get("visibilitychange") ?? [])].forEach((f) => f());
    let before = calls;
    for (const f of winListeners.get("k9w:clusters-changed") ?? []) f();
    await vi.waitFor(() => expect(calls).toBeGreaterThan(before));
    before = calls;
    (document as any).visibilityState = "hidden";
    visible();
    expect(calls).toBe(before);
    (document as any).visibilityState = "visible";
    visible();
    await vi.waitFor(() => expect(calls).toBeGreaterThan(before));
    m.dispose();
  });

  it("fills the namespace picker with the list of the latest request", async () => {
    let answer: (r: Response) => void = () => {};
    const m = mountApp({ path: "/ns/_all/pods" });
    await ready();
    const inner = globalThis.fetch;
    let asked = 0;
    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (!String(url).includes("/api/namespaces")) return inner(url, init);
      asked++;
      return new Promise<Response>((r) => (answer = r));
    });
    captured.env!.openNsPicker!();
    captured.env!.openNsPicker!();
    expect(asked).toBeGreaterThan(0);
    answer(new Response(JSON.stringify({ namespaces: ["only-one"] }), { status: 200 }));
    await vi.waitFor(() => expect(captured.dialogs.get("the namespace picker").names).toContain("only-one"));
    m.dispose();
  });

  it("adds the view's own entries to the row menu, and runs them by their key", async () => {
    const m = mountApp();
    await ready();
    const act = vi.fn();
    (document as any).getElementById = () => null;
    captured.env!.setView({
      ctxs: ["global", "nav"],
      helpTitle: "X",
      act,
      rowMenu: () => ({ hidden: [], labels: {}, title: "Own", extra: [{ label: "First", key: "x", press: "j", divider: true }, { label: "Second", press: "k" }] }),
    });
    openRowMenu({ x: 1, y: 1 });
    expect(captured.ctxMenu!.title).toBe("Own");
    const own = captured.ctxMenu!.items.slice(-2);
    expect(own.map((i) => [i.label, i.key])).toEqual([["First", "x"], ["Second", undefined]]);
    own[0]!.run();
    await vi.waitFor(() => expect(act).toHaveBeenCalled());
    m.dispose();
  });

  it("closes the command line before a header key, and starts a new conversation after they were deleted", async () => {
    const m = mountApp({ path: "/ns/default/pods" });
    await ready();
    press(":");
    captured.headerProps.onPress(":");
    captured.headerProps.onOverview();
    expect(m.router.route().resource).toBe("overview");
    captured.headerProps.onTerminals();
    expect(m.router.route().resource).toBe("k9w-terminals");
    captured.headerProps.onProfile();
    captured.views.get("Profile").onConversationsDeleted();
    runCmd("ai");
    const { aiStore } = await import("./ai/store");
    const fresh = vi.spyOn(aiStore(m.ws), "newConversation");
    captured.views.get("Profile").onConversationsDeleted();
    await vi.waitFor(() => expect(fresh).toHaveBeenCalled());
    m.dispose();
  });

  it("scrolls the toolbar with the wheel and collapses breadcrumbs that do not fit", async () => {
    let observed: (() => void) | undefined;
    const disconnect = vi.fn();
    const widths = { nav: 100, row: 1000 };
    const m = mountApp({ path: "/ns/default/pods" });
    await ready();
    const nav = findAll(m.root, "nav").find((n) => n.props.class === "crumbs") as any;
    const row = {
      get clientWidth() {
        return widths.row;
      },
      querySelector: () => ({ getBoundingClientRect: () => ({ width: 700 }) }),
    };
    nav.parentElement = row;
    Object.defineProperty(nav, "clientWidth", { get: () => widths.nav });
    nav.querySelectorAll = () => [0, 1, 2].map((i) => ({ getBoundingClientRect: () => ({ width: i === 0 ? 0 : 150 }), offsetWidth: 150 }));
    m.router.navigate({ ns: "default", resource: "deployments" });
    m.router.navigate({ ns: "default", resource: "pods", name: "p1", view: "containers" }, { child: true });
    await Promise.resolve();
    const more = () => findAll(m.root, "button").find((b) => b.props.class === "crumb crumb-more");
    expect(more()).toBeDefined();
    expect(more()!.props.title).not.toBe("");
    const md = { preventDefault: vi.fn() };
    more()!.props.onMouseDown(md);
    expect(md.preventDefault).toHaveBeenCalled();
    const popTo = vi.spyOn(m.router, "popTo");
    more()!.props.onClick();
    expect(popTo).toHaveBeenCalled();
    // Deeper down, the last folded crumb is a page of the history: it goes back to that entry.
    nav.querySelectorAll = () => [0, 1, 2, 3].map(() => ({ getBoundingClientRect: () => ({ width: 150 }), offsetWidth: 150 }));
    m.router.navigate({ ns: "default", resource: "pods" });
    m.router.navigate({ ns: "default", resource: "pods", name: "p1", view: "containers" }, { child: true });
    m.router.navigate({ ns: "default", resource: "pods", name: "p1", view: "describe" }, { child: true });
    await Promise.resolve();
    popTo.mockClear();
    more()!.props.onClick();
    expect(popTo).toHaveBeenCalledWith(1);

    const toolbar = findAll(m.root, "nav").find((n) => n.props.class === "toolbar")!;
    const target = { scrollLeft: 5 };
    toolbar.props.onWheel({ currentTarget: target, deltaY: 20 });
    expect(target.scrollLeft).toBe(25);
    captured.env!.flash("note", "warn");
    findAll(m.root, "button").find((b) => b.props.class === "flash-dismiss")!.props.onMouseDown(md);
    expect(observed).toBeUndefined();
    disconnect();
    m.dispose();
  });

  it("measures the breadcrumbs again when the footer is resized", async () => {
    let resized: (() => void) | undefined;
    const disconnect = vi.fn();
    const nodes: any[] = [];
    let width = 100;
    const m0 = mountApp();
    m0.dispose();
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(cb: () => void) {
          resized = cb;
        }
        observe(n: unknown) {
          nodes.push(n);
        }
        disconnect() {
          disconnect();
        }
      },
    );
    vi.stubGlobal("getComputedStyle", () => ({ columnGap: "4px" }));
    stubFetch();
    const { history } = makeHist("/ns/default/pods");
    const router = createRouter(history, "/ns/default/pods", "", "");
    const root = createNode("root");
    const dispose = render(() => createComponent(App as any, { router, ws: makeWs().ws, me: ADMIN_ME, onLoggedOut() {}, onDenied() {} }) as any, root);
    const nav = findAll(root, "nav").find((n) => n.props.class === "crumbs") as any;
    nav.parentElement = undefined;
    Object.defineProperty(nav, "clientWidth", { get: () => width });
    nav.querySelectorAll = () => [{ getBoundingClientRect: () => ({ width: 80 }) }, { getBoundingClientRect: () => ({ width: 80 }) }];
    resized!(); // before anything is measured: nothing is folded away
    expect(findAll(root, "button").some((b) => b.props.class === "crumb crumb-more")).toBe(false);
    router.navigate({ ns: "default", resource: "deployments", name: "web", view: "describe" });
    await Promise.resolve();
    const more = () => findAll(root, "button").find((b) => b.props.class === "crumb crumb-more");
    expect(more()).toBeDefined();
    expect(nodes).toHaveLength(1);
    // Reached without history: the folded crumbs lead back to the first one.
    const popTo = vi.spyOn(router, "popTo");
    more()!.props.onClick();
    expect(popTo).toHaveBeenCalledWith(0);
    width = 500;
    resized!();
    expect(more()).toBeUndefined();
    width = 0;
    resized!();
    expect(more()).toBeUndefined();
    dispose();
    expect(disconnect).toHaveBeenCalled();
  });

  it("tells the terminal tabs where node debug pods run, per cluster", async () => {
    const configure = vi.spyOn(terminals(), "configure");
    const features = { ...ADMIN_ME.features, debug: { nodeNamespace: "k9w-debug" } } as Me["features"];
    const m = mountApp({ me: { ...ADMIN_ME, clusterId: "c1", features } });
    await ready();
    const cfg = configure.mock.calls.at(-1)![0];
    expect(cfg.nodeNamespace!("c1")).toBe("k9w-debug");
    expect(cfg.nodeNamespace!("elsewhere")).toBeUndefined();
    configure.mockRestore();
    m.dispose();
  });

  it("adds no quick key for a namespace whose check ends after the app is gone", async () => {
    const m = mountApp({ path: "/ns/default/pods" });
    await ready();
    let answer: ((r: Response) => void) | undefined;
    const inner = globalThis.fetch;
    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
      if (!String(url).includes("/api/namespaces")) return inner(url, init);
      return new Promise<Response>((r) => (answer = r));
    });
    m.router.navigate({ ns: "latecomer", resource: "pods" });
    await vi.waitFor(() => expect(answer).toBeDefined());
    const setItem = vi.spyOn(localStorage, "setItem");
    m.dispose();
    answer!(new Response(JSON.stringify({ namespaces: ["latecomer"] }), { status: 200 }));
    for (let i = 0; i < 20; i++) await Promise.resolve();
    expect(setItem.mock.calls.some((c) => String(c[1]).includes("latecomer"))).toBe(false);
    setItem.mockRestore();
  });
});

describe("App: background reads, menus and fallbacks", () => {
  const json = (body: unknown, status = 200) => () => new Response(JSON.stringify(body), { status });
  const ready = () => vi.waitFor(() => expect(captured.views.has("ResourceList")).toBe(true));

  it("merges the server's usage history, answers header keys with no command line open, and opens node debug", async () => {
    const m = mountApp();
    await ready();
    m.emitStats({ t: "stats", cpu: 1, mem: 2, history: [{ cpu: 9, mem: 9 }, { cpu: 8, mem: 8 }, { cpu: 7, mem: 7 }] });
    expect(captured.headerProps.usageHistory.length).toBeGreaterThan(1);
    captured.headerProps.onPress("?");
    expect(captured.promptProps).toBeNull();
    captured.views.clear();
    m.router.navigate({ ns: "_", resource: "nodes", name: "n1", view: "debug" });
    expect(captured.views.has("ShellView")).toBe(true);
    m.dispose();
  });

  it("goes up from a described object to its list when there is no history", async () => {
    const m = mountApp({ path: "/ns/default/pods/p1/describe" });
    await vi.waitFor(() => expect(captured.views.has("TextView")).toBe(true));
    captured.env!.back();
    expect(m.router.route()).toEqual({ ns: "default", resource: "pods" });
    m.dispose();
  });

  it("goes to the list from the object's own crumb on a deep link", async () => {
    const m = mountApp({ path: "/ns/default/pods/p1/describe" });
    await vi.waitFor(() => expect(captured.views.has("TextView")).toBe(true));
    m.router.navigate({ ns: "default", resource: "pods", name: "p1" });
    const crumb = findAll(m.root, "button").find((b) => b.props.class === "crumb" && textOf(b).includes("p1"))!;
    crumb.props.onClick();
    expect(m.router.route()).toEqual({ ns: "default", resource: "pods" });
    m.dispose();
  });

  it("does not recheck an unchecked cluster from a hidden tab", async () => {
    vi.useFakeTimers();
    let calls = 0;
    const m = mountApp({ fetchOver: { "/api/clusters": () => (calls++, json({ clusters: [{ id: "default", displayName: "D", status: "unknown" }] })()) } });
    (document as any).visibilityState = "hidden";
    await vi.advanceTimersByTimeAsync(20);
    const before = calls;
    await vi.advanceTimersByTimeAsync(5_000);
    expect(calls).toBe(before);
    m.dispose();
  });

  it("goes from a description to the list when there is no history", async () => {
    const m = mountApp({ path: "/ns/default/pods/p1/describe" });
    await vi.waitFor(() => expect(captured.views.has("TextView")).toBe(true));
    vi.spyOn(m.router, "back").mockReturnValue(false);
    captured.env!.back();
    expect(m.router.route()).toEqual({ ns: "default", resource: "pods" });
    m.dispose();
  });

  it("goes from another view of an object to the object when there is no history", async () => {
    const m = mountApp({ path: "/ns/default/pods/p1/yaml" });
    await vi.waitFor(() => expect(captured.views.has("TextView")).toBe(true));
    // Nothing to go back to: the address was opened directly.
    vi.spyOn(m.router, "back").mockReturnValue(false);
    captured.env!.back();
    expect(m.router.route()).toEqual({ ns: "default", resource: "pods", name: "p1" });
    m.dispose();
  });

  it("reads the clusters on a timer only while the tab shows, faster for an unchecked or broken cluster", async () => {
    for (const status of ["unknown", "error", "ok"]) {
      vi.useFakeTimers();
      let calls = 0;
      const m = mountApp({ fetchOver: { "/api/clusters": () => (calls++, json({ clusters: [{ id: "default", displayName: "D", status }] })()) } });
      await vi.advanceTimersByTimeAsync(20);
      let before = calls;
      await vi.advanceTimersByTimeAsync(31_000);
      expect(calls).toBeGreaterThan(before);
      (document as any).visibilityState = "hidden";
      before = calls;
      await vi.advanceTimersByTimeAsync(40_000);
      expect(calls).toBe(before);
      m.dispose();
      vi.useRealTimers();
    }
  });

  it("ignores the namespace list of a superseded request, and keeps the open assistant for a conversation link", async () => {
    const answers: ((r: Response) => void)[] = [];
    const m = mountApp({ path: "/ns/_all/pods", fetchOver: { "/api/ai/conversations/gone": json({ error: { code: "not_found", message: "no" } }, 404) } });
    await ready();
    const inner = globalThis.fetch;
    vi.stubGlobal("fetch", (url: string, init?: RequestInit) => (String(url).includes("/api/namespaces") ? new Promise<Response>((r) => answers.push(r)) : inner(url, init)));
    captured.env!.openNsPicker!();
    captured.env!.openNsPicker!();
    answers[1]!(json({ namespaces: ["new"] })());
    await vi.waitFor(() => expect(captured.dialogs.get("the namespace picker").names).toContain("new"));
    answers[0]?.(json({ namespaces: ["stale"] })());
    await new Promise((r) => setTimeout(r, 0));
    expect(captured.dialogs.get("the namespace picker").names).not.toContain("stale");

    press(":");
    captured.promptProps.onSubmit("ai");
    setLinkedConv("gone");
    await vi.waitFor(() => expect(textOf(m.root)).toContain("conversation not found"), { timeout: 10_000 });
    m.dispose();
  });

  it("shows other keys and disabled entries in the row menu", async () => {
    const m = mountApp();
    await ready();
    captured.env!.setView({ ctxs: ["global", "nav", "table", "res", "delete"], helpTitle: "Pods", act: () => {}, rowMenu: () => ({ hidden: [], labels: { describe: "Same", yaml: "Same" }, disabled: ["delete"] }) });
    openRowMenu({ x: 1, y: 1 });
    const items = captured.ctxMenu!.items as any[];
    expect(items.filter((i) => i.disabled).map((i) => i.danger)).toEqual([true]);
    expect(items.some((i) => i.alsoKeys?.length)).toBe(true);
    m.dispose();
  });

  it("folds breadcrumbs with the default gaps when styles give none and there is no toolbar", async () => {
    vi.stubGlobal("ResizeObserver", undefined);
    const m = mountApp();
    await ready();
    vi.stubGlobal("getComputedStyle", () => ({ columnGap: "normal" }));
    const nav = findAll(m.root, "nav").find((n) => n.props.class === "crumbs") as any;
    nav.parentElement = { clientWidth: 1000, querySelector: () => null };
    Object.defineProperty(nav, "clientWidth", { get: () => 900 });
    nav.querySelectorAll = () => [0, 1, 2].map(() => ({ getBoundingClientRect: () => ({ width: 180 }), offsetWidth: 180 }));
    m.router.navigate({ ns: "default", resource: "deployments", name: "web", view: "describe" });
    await Promise.resolve();
    // 40% of the row is 400px: three crumbs of 180px with 8px gaps do not fit.
    expect(findAll(m.root, "button").some((b) => b.props.class === "crumb crumb-more")).toBe(true);
    m.dispose();
  });
});
