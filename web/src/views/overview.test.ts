// Mounts the real OverviewView (src/test/renderer.ts) on a canned report: the keys move between
// blocks and rows, Enter and d go where the row says, and the report is read again while the
// page is visible only.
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
  const start = router.route();
  const nav = vi.spyOn(router, "navigate");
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
          return createComponent(OverviewView as any, { route: start });
        },
      }) as any,
    root,
  );
  const press = (key: string, shiftKey = false) => {
    const b = BINDINGS.find((x) => view!.ctxs.includes(x.ctx) && x.keys.includes(key)) as Binding;
    view!.act(b, { key, shiftKey } as KeyboardEvent);
  };
  return { root, nav, press, view: () => view!, cursors, flash, dispose };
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
  it("shows the four blocks and moves with 1-4, Tab and j/k", async () => {
    const t = setup();
    await tick();
    const text = textOf(t.root);
    for (const s of ["Needs attention", "Namespaces", "Cluster & nodes", "Warning events & changes", "shop/web-1", "CrashLoopBackOff", "3/3 ready, 1 cordoned", "scaled to 3"]) expect(text).toContain(s);
    expect(t.view().ctxs).toEqual(["global", "nav", "overview"]);
    // Enter on the first row of block 1: the pod's list, filtered to it, cursor on it, as a child view.
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "shop", resource: "pods", filter: "web-1" }, { child: true });
    expect(t.cursors.get("/ns/shop/pods")).toEqual({ ns: "shop", name: "web-1" });
    // j: the cordoned node; d describes it.
    t.press("j");
    t.press("d");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "_", resource: "nodes", name: "n2", view: "describe" }, { child: true });
    // 2: namespaces; Enter opens the pods of the namespace.
    t.press("2");
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "shop", resource: "pods" }, { child: true });
    // Tab: the cluster block; its Health row opens the diagnostic (!).
    t.press("Tab");
    t.press("G");
    t.press("Enter");
    expect(h.pressed).toEqual(["!"]);
    // Shift-Tab back to namespaces, Tab twice to events: Enter on the event group opens its object.
    t.press("Tab", true);
    t.press("4");
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "shop", resource: "pods", filter: "web-1" }, { child: true });
    // The cursor block and row are remembered for Esc back to the overview.
    expect(t.cursors.get("/ns/_/overview")).toEqual({ ns: "3", name: "e|BackOff" });
    t.dispose();
  });

  it("filters the block with the cursor; Esc clears the filter first", async () => {
    const t = setup();
    await tick();
    t.press("2");
    t.view().filter!.set("empty");
    await tick();
    expect(textOf(t.root)).not.toContain("1.5"); // the shop row's CPU is filtered out
    t.press("Enter");
    expect(t.nav).toHaveBeenLastCalledWith({ ns: "empty", resource: "pods" }, { child: true });
    t.press("Escape");
    expect(t.view().filter!.value()).toBe("");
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
