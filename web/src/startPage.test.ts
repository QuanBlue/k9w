import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setPrefChangedHandler } from "./prefsBus";
import { createRouter, DEFAULT_ROUTE, resolve, type HistoryLike } from "./router";
import {
  clearLastViewedRoute,
  describeStartPath,
  isRootLocation,
  isValidStartPath,
  LAST_VIEWED_VALUE,
  lastViewedStartPath,
  noteLastViewedRoute,
  OVERVIEW_START,
  parseStartRoute,
  PULSES_START,
  readStartPath,
  readStartRoute,
  START_KEY,
  startPageOptions,
  writeStartPath,
} from "./startPage";

function memStore(init: Record<string, string> = {}) {
  const m = new Map(Object.entries(init));
  return {
    m,
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
    removeItem: (k: string) => void m.delete(k),
  };
}

function fakeHistory() {
  const entries: { url: string; state: unknown }[] = [{ url: "", state: null }];
  let i = 0;
  const calls: string[] = [];
  const h: HistoryLike = {
    get state() {
      return entries[i]!.state;
    },
    pushState: (s, _u, url) => {
      entries.splice(i + 1);
      entries.push({ url, state: s });
      i++;
      calls.push("push " + url);
    },
    replaceState: (s, _u, url) => {
      entries[i] = { url, state: s };
      calls.push("replace " + url);
    },
    back: () => {},
    go: () => {},
  };
  return { h, calls, url: () => entries[i]!.url };
}

beforeEach(() => {
  clearLastViewedRoute();
});

afterEach(() => {
  setPrefChangedHandler(undefined);
  clearLastViewedRoute();
  vi.unstubAllGlobals();
});

describe("startPage validation", () => {
  it.each([
    "/ns/_/overview",
    "/ns/_all/pulses",
    "/ns/default/pods",
    "/ns/team-a/deployments?filter=web",
    "/c/prod/ns/default/pods",
    "/c/prod/ns/_all/pulses",
  ])("accepts valid internal route %s", (path) => {
    expect(isValidStartPath(path)).toBe(true);
    expect(parseStartRoute(path)).not.toBeNull();
  });

  it.each([
    "",
    "/",
    "//evil",
    "//evil.example/ns/default/pods",
    "https://evil.example/ns/default/pods",
    "http://evil.example",
    "javascript:alert(1)",
    "/ns/../..",
    "/ns/default/..",
    "/ns/default/%2e%2e",
    "/ns/default/%2e",
    "/ns/default/pods#evil",
    "/ns/default\\pods",
    "/ns/default/pods\n",
    "/ns/default/pods/",
    "/api/me",
    "/ns/default/pods?" + "a".repeat(520),
  ])("rejects hostile or invalid value %j", (bad) => {
    expect(isValidStartPath(bad)).toBe(false);
    expect(parseStartRoute(bad)).toBeNull();
  });
});

describe("startPage storage and options", () => {
  it("reads, writes, clears overview to default, and ignores hostile stored values", () => {
    const store = memStore();
    const changed = vi.fn();
    setPrefChangedHandler(changed);

    expect(readStartPath(store)).toBe("");
    expect(readStartRoute(store)).toBeNull();

    expect(writeStartPath(PULSES_START, store)).toBe(true);
    expect(store.m.get(START_KEY)).toBe(PULSES_START);
    expect(readStartPath(store)).toBe(PULSES_START);
    expect(readStartRoute(store)).toEqual({ ns: "_all", resource: "pulses" });
    expect(changed).toHaveBeenCalledTimes(1);

    // Rejecting a hostile path leaves the saved value untouched
    expect(writeStartPath("//evil.example", store)).toBe(false);
    expect(store.m.get(START_KEY)).toBe(PULSES_START);

    // Saving overview or "" removes the key
    expect(writeStartPath(OVERVIEW_START, store)).toBe(true);
    expect(store.m.has(START_KEY)).toBe(false);
    expect(readStartPath(store)).toBe("");

    // Hostile value already in storage falls back to overview ("")
    store.m.set(START_KEY, "https://evil.example");
    expect(readStartPath(store)).toBe("");
    expect(readStartRoute(store)).toBeNull();
  });

  it("tracks the last non-profile page viewed and builds picker options", () => {
    noteLastViewedRoute({ ns: "_", resource: "k9w-profile", name: "preferences" });
    expect(lastViewedStartPath()).toBeNull();

    noteLastViewedRoute({ ns: "team-a", resource: "pods", filter: "api" });
    expect(lastViewedStartPath()).toBe("/ns/team-a/pods?filter=api");
    expect(describeStartPath("/ns/team-a/pods?filter=api")).toBe("pods · team-a · /api");
    expect(describeStartPath(PULSES_START)).toBe("Pulses");
    expect(describeStartPath("")).toBe("Overview");

    const opts = startPageOptions("/ns/staging/services", [
      { id: "b1", name: "Prod pods", path: "/c/prod/ns/default/pods" },
      { id: "b2", name: "Duplicate pulses", path: PULSES_START },
    ]);
    expect(opts.map((o) => o.value)).toEqual([
      "",
      PULSES_START,
      "/c/prod/ns/default/pods",
      "/ns/staging/services",
      LAST_VIEWED_VALUE,
    ]);
    expect(opts[opts.length - 1]!.label).toContain("Use the last page I viewed");
    expect(opts[opts.length - 1]!.note).toBe("/ns/team-a/pods?filter=api");
  });

  it("detects root location with and without base path", () => {
    expect(isRootLocation("/", "")).toBe(true);
    expect(isRootLocation("", "")).toBe(true);
    expect(isRootLocation("/", "?foo=1")).toBe(false);
    expect(isRootLocation("/ns/_/overview", "")).toBe(false);
    expect(isRootLocation("/a/k9w/", "", "/a/k9w")).toBe(true);
    expect(isRootLocation("/a/k9w", "", "/a/k9w")).toBe(true);
    expect(isRootLocation("/a/k9w/ns/default/pods", "", "/a/k9w")).toBe(false);
  });
});

describe("router start page behaviour", () => {
  it("applies start route on root '/' only, keeps deep links and unknown paths untouched, and never loops", () => {
    const pulses = parseStartRoute(PULSES_START)!;
    expect(resolve("/", "", pulses)).toEqual({ route: pulses, redirect: PULSES_START });
    expect(resolve("/ns/shop/pods", "", pulses)).toEqual({ route: { ns: "shop", resource: "pods" } });
    expect(resolve("/ns/_/overview", "", pulses)).toEqual({ route: DEFAULT_ROUTE });
    expect(resolve("/nope", "", pulses)).toEqual({ route: DEFAULT_ROUTE, redirect: OVERVIEW_START, unknown: "/nope" });

    // Router opened at root "/" starts with openedAtRoot=true, hasNavigated=false
    const rootHist = fakeHistory();
    const rRoot = createRouter(rootHist.h, "/");
    expect(rRoot.openedAtRoot).toBe(true);
    expect(rRoot.hasNavigated()).toBe(false);
    rRoot.applyStart(pulses);
    expect(rootHist.url()).toBe(PULSES_START);
    expect(rRoot.route()).toEqual(pulses);
    expect(rRoot.hasNavigated()).toBe(false);
    // Applying same start route again is a no-op (no loop, no extra replaceState)
    const count = rootHist.calls.length;
    rRoot.applyStart(pulses);
    expect(rootHist.calls.length).toBe(count);

    // User navigation marks hasNavigated=true
    rRoot.navigate({ ns: "default", resource: "pods" });
    expect(rRoot.hasNavigated()).toBe(true);

    // Deep link sets openedAtRoot=false
    const deepHist = fakeHistory();
    const rDeep = createRouter(deepHist.h, "/ns/shop/pods");
    expect(rDeep.openedAtRoot).toBe(false);
    expect(rDeep.route()).toEqual({ ns: "shop", resource: "pods" });
  });
});

describe("start pages of one cluster", () => {
  it("are described with the cluster they belong to", () => {
    expect(describeStartPath("/c/c-2/ns/_/overview")).toBe("Overview (@c-2)");
    expect(describeStartPath("/c/c-2/ns/_all/pulses")).toBe("Pulses (all namespaces, @c-2)");
    expect(describeStartPath("/c/c-2/ns/shop/pulses")).toBe("Pulses (shop, @c-2)");
    expect(describeStartPath("/ns/shop/pulses")).toBe("Pulses (shop)");
  });
});

describe("start page labels and records", () => {
  it("names a cluster's overview and keeps the overview as no start page", () => {
    expect(describeStartPath("/c/prod/ns/_/overview")).toBe("Overview (@prod)");
    expect(describeStartPath("/ns/_/nodes")).toBe("nodes");
    expect(describeStartPath("/ns/shop/overview")).toBe("Overview");
    expect(readStartPath(memStore({ [START_KEY]: OVERVIEW_START }))).toBe("");
  });

  it("does not record a route too long to be a start page", () => {
    clearLastViewedRoute();
    noteLastViewedRoute({ ns: "default", resource: "pods", filter: "x".repeat(3000) });
    expect(lastViewedStartPath()).toBeNull();
  });

  it("measures the length in characters where there is no TextEncoder", async () => {
    vi.resetModules();
    vi.stubGlobal("TextEncoder", undefined);
    try {
      const old = await import("./startPage");
      expect(old.isValidStartPath("/ns/default/pods")).toBe(true);
      expect(old.isValidStartPath(`/ns/default/pods?filter=${"x".repeat(3000)}`)).toBe(false);
    } finally {
      vi.unstubAllGlobals();
      vi.resetModules();
    }
  });
});

describe("a start page on another cluster", () => {
  it("is applied with its cluster in the URL", () => {
    const hist = fakeHistory();
    const r = createRouter(hist.h, "/");
    r.applyStart({ cluster: "prod", ns: "default", resource: "pods" });
    expect(hist.url()).toBe("/c/prod/ns/default/pods");
  });
});
