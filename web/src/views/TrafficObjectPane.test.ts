// The views inside the side panel of the traffic graph: what stays in it and what takes the page.
import { afterEach, describe, expect, it, vi } from "vitest";
import { currentCluster, setCurrentCluster } from "../cluster";
import type { Route } from "../router";
import { createComponent, createNode, findAll, insert, render, textOf } from "../test/renderer";
import { EnvCtx, useEnv, type Env, type ViewHandle } from "./env";
import { paneRouter, TrafficObjectPane } from "./TrafficObjectPane";

const h = vi.hoisted(() => ({ env: null as any, boom: false, stub: null as any }));
h.stub = (name: string, p: any) => {
  if (h.boom) throw new Error("no luck");
  h.env = useEnv();
  const el = createNode(name);
  insert(el, () => [p.route.name, p.route.container, p.kind].filter(Boolean).join("/"));
  return el;
};
vi.mock("./TextView", () => ({ TextView: (p: any) => h.stub("text", p) }));
vi.mock("./TableView", () => ({ ResourceList: (p: any) => h.stub("list", p), ContainersList: (p: any) => h.stub("containers", p) }));
vi.mock("./LogsView", () => ({ LogsView: (p: any) => h.stub("logs", p) }));
vi.mock("./MultiLogsView", () => ({ default: (p: any) => h.stub("multilogs", p) }));
vi.mock("../components/Frame", () => ({ Banner: (p: any) => ((el) => (insert(el, () => p.children), el))(createNode("banner")) }));

const RES: Record<string, object> = {
  deployments: { group: "apps", resource: "deployments", urlName: "deployments" },
  pods: { group: "", resource: "pods", urlName: "pods" },
};
const web: Route = { ns: "shop", resource: "deployments", name: "web", view: "describe" };
const pod = (view: Route["view"], container?: string): Route => ({ ns: "shop", resource: "pods", name: "web-1", view, ...(container ? { container } : {}) });
const tick = () => new Promise((r) => setTimeout(r, 0));

function mount(route: Route) {
  const calls = { view: vi.fn(), route: vi.fn(), back: vi.fn(), leave: vi.fn(), full: vi.fn(), outer: vi.fn(), flash: vi.fn() };
  const outer = {
    get reg() {
      return { resolve: (r: string) => (RES[r] ? { ok: RES[r] } : { error: "none" }) };
    },
    router: { navigate: calls.outer },
    flash: calls.flash,
    back: calls.outer,
    setView: calls.outer,
    setFullScreen: calls.outer,
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: outer,
        get children() {
          return createComponent(TrafficObjectPane as any, { route, onView: calls.view, onRoute: calls.route, onBack: calls.back, onLeave: calls.leave, onFullScreen: calls.full });
        },
      }) as any,
    root,
  );
  const shows = (tag: string) => findAll(root, tag).map(textOf);
  return { root, dispose, calls, shows };
}

afterEach(() => {
  h.boom = false;
  setCurrentCluster(undefined);
});

describe("traffic panel views", () => {
  it("walks from the pods to a pod's logs and back without touching the page", async () => {
    const t = mount({ ...web, view: "pods" });
    expect(t.shows("list")).toEqual(["web"]);
    expect(h.env.pane).toBe(true);
    // A list writes its filter into the address in place: the view stays.
    const env = h.env;
    h.env.router.navigate({ ...web, view: "pods", filter: "x" }, { replace: true });
    expect(h.env).toBe(env);
    expect(h.env.router.route().filter).toBe("x");
    h.env.router.navigate(pod("containers"), { child: true });
    expect(t.shows("containers")).toEqual(["web-1"]);
    h.env.router.navigate(pod("logs", "app"), { child: true });
    expect(t.shows("logs")).toEqual(["web-1/app"]);
    expect(t.calls.route).toHaveBeenLastCalledWith(expect.objectContaining({ name: "web-1", view: "logs", container: "app" }));
    h.env.back();
    expect(t.shows("containers")).toEqual(["web-1"]);
    h.env.back();
    expect(t.shows("list")).toEqual(["web"]);
    expect(h.env.router.route().filter).toBe("x");
    expect(t.calls.back).not.toHaveBeenCalled();
    h.env.back();
    expect(t.calls.back).toHaveBeenCalledTimes(1);
    expect(t.calls.outer).not.toHaveBeenCalled();
    t.dispose();
  });

  it("shows the text views and the logs of several containers", async () => {
    const t = mount(web);
    expect(t.shows("text")).toEqual(["web/describe"]);
    h.env.router.navigate({ ...web, view: "yaml" }, { child: true });
    expect(t.shows("text")).toEqual(["web/yaml"]);
    for (const r of [{ ...web, view: "logs" as const }, pod("logs", "*")]) {
      h.env.router.navigate(r, { child: true });
      await tick();
      await tick();
      expect(t.shows("multilogs")).toHaveLength(1);
    }
    t.dispose();
  });

  it("hands what needs the page to the page", () => {
    const t = mount({ ...web, view: "pods" });
    for (const r of [pod("shell", "app"), pod("edit"), { ns: "shop", resource: "nodes" }]) {
      h.env.router.navigate(r, { child: true });
      expect(t.calls.leave).toHaveBeenLastCalledWith(r);
    }
    expect(t.shows("list")).toEqual(["web"]);
    t.dispose();
  });

  it("passes the keys, full screen and messages on, and takes its keys back at the end", () => {
    const t = mount(web);
    const v = { ctxs: ["text"] } as unknown as ViewHandle;
    h.env.setView(v);
    expect(t.calls.view).toHaveBeenLastCalledWith(v);
    h.env.setFullScreen(true);
    expect(t.calls.full).toHaveBeenLastCalledWith(true);
    h.env.flash("hi");
    expect(t.calls.flash).toHaveBeenCalledWith("hi");
    t.dispose();
    expect(t.calls.view).toHaveBeenLastCalledWith(null);
  });

  it("says when a view cannot be shown", () => {
    const none = mount({ ...web, resource: "gadgets" });
    expect(none.shows("banner").join()).toContain('unknown resource "gadgets"');
    none.dispose();
    h.boom = true;
    const t = mount(web);
    expect(t.shows("banner").join()).toContain("no luck");
    t.dispose();
  });

  it("stays in the cluster of the page", () => {
    setCurrentCluster("prod");
    const leave = vi.fn();
    const r = paneRouter({ ...web, cluster: "prod" }, leave);
    r.navigate(pod("containers"), { child: true });
    expect(r.route().cluster).toBe("prod");
    expect(currentCluster()).toBe("prod");
    expect(r.back()).toBe(true);
    expect(r.back()).toBe(false);
  });
});
