// Mounts the real OverviewView (src/test/renderer.ts) on a canned report: the summary's cards
// filter in place and open their details with Enter or 1-4 (child views of their own address), the keys move between cards and rows,
// Enter and d go where the row says, and the report is read again while the page is visible only.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Binding } from "../keys";
import { BINDINGS } from "../keys";
import { createRouter } from "../router";
import { createComponent, createNode, render, textOf } from "../test/renderer";
import { REPORT } from "../test/overview";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import OverviewView from "./OverviewView";

const h = vi.hoisted(() => ({ reads: 0, report: null as unknown, pressed: [] as string[] }));
vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  request: async (path: string) => {
    if (path !== "/api/overview") throw new Error(path);
    h.reads++;
    return h.report;
  },
}));
vi.mock("../components/Frame", () => ({ Frame: (p: { children: unknown }) => p.children, Banner: () => null }));
vi.mock("../pressKey", () => ({ pressKey: (k: string) => h.pressed.push(k) }));

const tick = () => vi.advanceTimersByTimeAsync(50);
const reg = {
  byGroupResource: (g: string, r: string) =>
    (({ "/pods": { urlName: "pods", namespaced: true }, "/nodes": { urlName: "nodes", namespaced: false }, "apps/deployments": { urlName: "deployments", namespaced: true } }) as Record<string, any>)[`${g}/${r}`],
};

let visibility = "visible";
let onVis: (() => void) | undefined;

function setup() {
  const history = { state: null, pushState() {}, replaceState() {}, back() {}, go() {} };
  const router = createRouter(history, "/ns/_/overview");
  // Overview addresses move the router (the summary and its details are this view); others leave
  // it, which unmounts it in the app: here they are only recorded.
  const go = router.navigate.bind(router);
  const nav = vi.spyOn(router, "navigate").mockImplementation((r, o) => (r.resource === "overview" ? go(r, o) : undefined));
  let view: ViewHandle | null = null;
  const cursors = new Map<string, { ns: string; name: string }>();
  const flash = vi.fn();
  const env = {
    router,
    reg,
    me: { cluster: "kind-dev" },
    back: vi.fn(),
    flash,
    setView: (v: ViewHandle | null) => (view = v),
    rememberCursor: (p: string, ns: string, name: string) => cursors.set(p, { ns, name }),
    recallCursor: (p: string) => cursors.get(p),
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(OverviewView as any, {
            get route() {
              return router.route();
            },
          });
        },
      }) as any,
    root,
  );
  const press = (key: string, shiftKey = false) => {
    const b = BINDINGS.find((x) => view!.ctxs.includes(x.ctx) && x.keys.includes(key)) as Binding;
    view!.act(b, { key, shiftKey } as KeyboardEvent);
  };
  return { root, nav, press, view: () => view!, cursors, flash, dispose, router, back: env.back as ReturnType<typeof vi.fn> };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.reads = 0;
  h.report = REPORT;
  h.pressed = [];
  visibility = "visible";
  vi.stubGlobal("document", {
    get visibilityState() {
      return visibility;
    },
    addEventListener: (t: string, f: () => void) => t === "visibilitychange" && (onVis = f),
    removeEventListener() {},
    querySelector: () => null,
  });
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("overview view", () => {
  it("opens on the summary: the cards, no long list; Tab moves the focus, Enter opens the card", async () => {
    const t = setup();
    await tick();
    const text = textOf(t.root);
    for (const s of ["Needs attention", "Namespaces", "Cluster & nodes", "Warning events & changes", "shop/web-1", "CrashLoopBackOff", "3/3 ready, 1 cordoned", "2 Warning events in 1 reason, 1 changed workload"]) expect(text).toContain(s);
    expect(text).not.toContain("scaled to 3"); // the changes are listed in the detail only
    expect(t.view().ctxs).toEqual(["global", "nav", "overview"]);
    expect(t.view().filter).toBeUndefined();
    t.press("Tab");
    expect(t.view().numHints!.find((x) => x.active)!.key).toBe("2");
    t.press("j");
    t.press("k");
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "namespaces" }, { child: true });
    // The card is remembered for the way back.
    expect(t.cursors.get("/ns/_/overview")).toEqual({ ns: "1", name: "" });
    expect(t.router.route().name).toBe("namespaces");
    expect(textOf(t.root)).toContain("empty");
    t.dispose();
  });

  it("opens a detail with 1-4; there the rows act, and 1-4 and Tab switch details in place", async () => {
    const t = setup();
    await tick();
    t.press("1");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "attention" }, { child: true });
    await tick();
    // Enter on the first row: the pod's list, filtered to it, cursor on it, as a child view.
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "shop", resource: "pods", filter: "web-1" }, { child: true });
    expect(t.cursors.get("/ns/shop/pods")).toEqual({ ns: "shop", name: "web-1" });
    // j: the cordoned node; d describes it.
    t.press("j");
    t.press("d");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "nodes", name: "n2", view: "describe" }, { child: true });
    // 2: namespaces in place; Enter opens the pods of the namespace.
    t.press("2");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "namespaces" }, { replace: true });
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "shop", resource: "pods" }, { child: true });
    // Tab: the cluster; its Health row opens the diagnostic (!).
    t.press("Tab");
    t.press("G");
    t.press("Enter");
    expect(h.pressed).toEqual(["!"]);
    // 4: the events; Enter on the event group opens its object, and the row is remembered.
    t.press("4");
    await tick();
    expect(textOf(t.root)).toContain("scaled to 3");
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "shop", resource: "pods", filter: "web-1" }, { child: true });
    expect(t.cursors.get("/ns/_/overview/events")).toEqual({ ns: "3", name: "e|BackOff" });
    // Esc without a filter: back (to the summary).
    t.press("Escape");
    expect(t.back).toHaveBeenCalled();
    t.dispose();
  });

  it("c filters Needs attention in place on the summary; Enter opens it with that preset", async () => {
    const t = setup();
    await tick();
    t.press("Tab"); // another card focused: c brings the focus back
    t.press("c");
    expect(t.nav).not.toHaveBeenCalled(); // in place: the address stays
    expect(t.view().numHints!.find((x) => x.active)!.key).toBe("1");
    await tick();
    expect(textOf(t.root)).toContain("/reason CrashLoopBackOff&gt;");
    expect(textOf(t.root)).not.toContain("n2Cordoned"); // the cordoned node's row is filtered out
    // Esc clears the card's filter first, without going back.
    t.press("Escape");
    await tick();
    expect(t.back).not.toHaveBeenCalled();
    expect(textOf(t.root)).not.toContain("/reason");
    t.press("c");
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "attention", only: "CrashLoopBackOff" }, { child: true });
    await tick();
    expect(textOf(t.root)).not.toContain("n2");
    t.press("c");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "attention", only: "Cordoned" }, { replace: true });
    t.press("c");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "overview", name: "attention" }, { replace: true });
    t.dispose();
  });

  it("filters a detail; Esc clears the filter first", async () => {
    const t = setup();
    await tick();
    t.press("2");
    await tick();
    t.view().filter!.set("empty");
    await tick();
    expect(textOf(t.root)).not.toContain("1.5"); // the shop row's CPU is filtered out
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "empty", resource: "pods" }, { child: true });
    t.press("Escape");
    expect(t.view().filter!.value()).toBe("");
    expect(t.back).not.toHaveBeenCalled();
    t.dispose();
  });

  it("hides the cluster block of a user who may not read the nodes", async () => {
    h.report = { ...REPORT, limited: true, cluster: undefined };
    const t = setup();
    await tick();
    expect(textOf(t.root)).not.toContain("Cluster & nodes");
    expect(textOf(t.root)).toContain("counted over your namespaces only");
    t.press("3");
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("may not read the nodes"), "warn");
    t.dispose();
  });

  it("reads the report every 10 s while visible, not while hidden", async () => {
    const t = setup();
    await tick();
    expect(h.reads).toBe(1);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(h.reads).toBe(2);
    visibility = "hidden";
    onVis!();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(h.reads).toBe(2);
    visibility = "visible";
    onVis!();
    await tick();
    expect(h.reads).toBe(3);
    t.dispose();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(h.reads).toBe(3);
  });
});
