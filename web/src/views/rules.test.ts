import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRouter, type Route } from "../router";
import { createComponent, createNode, render } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { RulesView } from "./RulesView";
import type { ResourceInfo } from "../resources";
import type { TableFrame } from "../ws/protocol";

const h = vi.hoisted(() => ({
  getObjectJson: vi.fn(),
  tableFrameProps: null as any,
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getObjectJson: (...a: unknown[]) => h.getObjectJson(...a),
}));

vi.mock("./TableView", async (orig) => ({
  ...(await orig<typeof import("./TableView")>()),
  focusGrid: vi.fn(),
  TableFrame: (p: any) => {
    h.tableFrameProps = p;
    return null;
  },
}));

const roleRes: ResourceInfo = {
  group: "rbac.authorization.k8s.io",
  version: "v1",
  resource: "roles",
  kind: "Role",
  title: "Roles",
  urlName: "roles",
  gvr: "rbac.authorization.k8s.io/v1/roles",
  namespaced: true,
  shortNames: [],
  verbs: ["get", "list", "watch"],
};

const clusterRoleRes: ResourceInfo = {
  ...roleRes,
  resource: "clusterroles",
  kind: "ClusterRole",
  title: "ClusterRoles",
  urlName: "clusterroles",
  gvr: "rbac.authorization.k8s.io/v1/clusterroles",
  namespaced: false,
};

function setup(route: Route, res: ResourceInfo) {
  const history = { state: null, pushState() {}, replaceState() {}, back() {}, go() {} };
  const router = createRouter(history, "/ns/default/roles");
  const navigate = vi.spyOn(router, "navigate");
  let onFrame: ((f: TableFrame) => void) | undefined;
  const unsub = vi.fn();
  let view: ViewHandle | null = null;
  const env = {
    router,
    ws: {
      subscribe: vi.fn((_gvr: string, _ns: string, cb: (f: TableFrame) => void) => {
        onFrame = cb;
        return unsub;
      }),
    },
    flash: vi.fn(),
    back: vi.fn(),
    setView: (v: ViewHandle | null) => (view = v),
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(RulesView as any, { route, res });
        },
      }) as any,
    root,
  );
  return { env, navigate, unsub, dispose, frame: (f: TableFrame) => onFrame?.(f), view: () => view! };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.getObjectJson.mockReset();
  h.tableFrameProps = null;
});
afterEach(() => {
  vi.useRealTimers();
});

describe("RulesView", () => {
  it("loads role rules, preserves selection on watch diff, coalesces inflight reloads, and handles keys", async () => {
    let resolveSecond!: (v: unknown) => void;
    h.getObjectJson
      .mockResolvedValueOnce({
        object: {
          rules: [
            { apiGroups: [""], resources: ["pods"], verbs: ["get", "list"] },
            { apiGroups: [""], resources: ["secrets"], verbs: ["get"] },
          ],
        },
      })
      .mockImplementationOnce(() => new Promise((r) => (resolveSecond = r)))
      .mockRejectedValueOnce(new Error("transient"));

    const t = setup({ ns: "default", resource: "roles", name: "reader", view: "rules" }, roleRes);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getObjectJson).toHaveBeenCalledTimes(1);
    expect(h.tableFrameProps.scope).toBe("default/reader");
    expect(h.tableFrameProps.label).toBe("Rules of Role default/reader");
    expect(h.tableFrameProps.m.total()).toBeGreaterThan(0);

    // Move selection down via tableKeys
    t.view().act({ action: "down", key: "j", desc: "", ctx: "table" } as any, {} as KeyboardEvent);
    const selectedUid = h.tableFrameProps.m.selectedRow()?.uid;
    expect(selectedUid).toBeTruthy();

    // Non-diff frame is ignored
    t.frame({ id: "1", t: "cols", cols: [] });
    // Two diff frames within 1s schedule one reload
    t.frame({ id: "1", t: "diff", upd: [] });
    t.frame({ id: "1", t: "diff", upd: [] });
    await vi.advanceTimersByTimeAsync(1000);
    expect(h.getObjectJson).toHaveBeenCalledTimes(2);

    // Diff arriving while inflight sets again=true, which schedules another reload after settle
    t.frame({ id: "1", t: "diff", upd: [] });
    await vi.advanceTimersByTimeAsync(1000);
    // Still 2 because inflight is true
    expect(h.getObjectJson).toHaveBeenCalledTimes(2);

    resolveSecond({
      object: {
        rules: [
          { apiGroups: [""], resources: ["pods"], verbs: ["get", "list"] },
          { apiGroups: [""], resources: ["secrets"], verbs: ["get"] },
        ],
      },
    });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.tableFrameProps.m.selectedRow()?.uid).toBe(selectedUid);

    // Coalesced reload fires after 1000ms
    await vi.advanceTimersByTimeAsync(1000);
    expect(h.getObjectJson).toHaveBeenCalledTimes(3);

    // describe and yaml navigate; other actions no-op
    t.view().act({ action: "describe", key: "d", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenCalledWith({ ns: "default", resource: "roles", name: "reader", view: "describe" }, { child: true });
    t.view().act({ action: "yaml", key: "y", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenCalledWith({ ns: "default", resource: "roles", name: "reader", view: "yaml" }, { child: true });
    t.view().act({ action: "logs", key: "l", desc: "", ctx: "pod" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenCalledTimes(2);

    t.dispose();
    expect(t.unsub).toHaveBeenCalled();
  });

  it("shows error on initial failure and ignores late responses after unmount", async () => {
    h.getObjectJson.mockRejectedValueOnce(new Error("forbidden"));
    const t = setup({ ns: "_", resource: "clusterroles", name: "admin", view: "rules" }, clusterRoleRes);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.tableFrameProps.scope).toBe("admin");
    expect(h.tableFrameProps.error).toContain("cannot read ClusterRole admin: forbidden");
    t.dispose();

    // Unmount before resolve/reject
    let resFn!: (v: unknown) => void;
    let rejFn!: (e: unknown) => void;
    h.getObjectJson.mockImplementationOnce(() => new Promise((r) => (resFn = r)));
    const t2 = setup({ ns: "_", resource: "clusterroles", name: "admin", view: "rules" }, clusterRoleRes);
    t2.dispose();
    resFn({ object: { rules: [] } });
    await vi.advanceTimersByTimeAsync(10);

    h.getObjectJson.mockImplementationOnce(() => new Promise((_r, j) => (rejFn = j)));
    const t3 = setup({ ns: "_", resource: "clusterroles", name: "admin", view: "rules" }, clusterRoleRes);
    t3.dispose();
    rejFn(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);
  });
});

describe("RulesView: retry", () => {
  it("re-reads the role after a failed first read, from the key and from the problem panel", async () => {
    h.getObjectJson.mockRejectedValueOnce(new Error("forbidden"));
    const t = setup({ ns: "default", resource: "roles", name: "reader", view: "rules" }, roleRes);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.tableFrameProps.retryKey).toBe(true);
    expect(h.tableFrameProps.problem?.title).toContain("forbidden");

    h.getObjectJson.mockResolvedValue({ object: { rules: [{ apiGroups: [""], resources: ["pods"], verbs: ["get"] }] } });
    t.view().act({ action: "retry" } as any, {} as KeyboardEvent);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getObjectJson).toHaveBeenCalledTimes(2);
    expect(h.tableFrameProps.error).toBeNull();
    expect(h.tableFrameProps.m.total()).toBe(1);

    h.tableFrameProps.onRetry();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getObjectJson).toHaveBeenCalledTimes(3);
    t.dispose();
  });
});
