import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Registry } from "../resources";
import { createRouter, type Route } from "../router";
import { DISCOVERY } from "../test/fixtures";
import { createComponent, createNode, render } from "../test/renderer";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { XRayView } from "./XRayView";
import type { XTree } from "../xray";

const h = vi.hoisted(() => ({
  getXRay: vi.fn(),
  openShell: vi.fn(),
  frameProps: null as any,
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getXRay: (...a: unknown[]) => h.getXRay(...a),
}));

vi.mock("../components/Frame", () => ({
  Banner: (p: { children: unknown }) => p.children,
}));

vi.mock("./TableView", async (orig) => ({
  ...(await orig<typeof import("./TableView")>()),
  focusGrid: vi.fn(),
  openShell: (...a: unknown[]) => h.openShell(...a),
  TableFrame: (p: any) => {
    h.frameProps = p;
    return p.bar ?? null;
  },
}));

const reg = new Registry(DISCOVERY);
const deployRes = reg.byGroupResource("apps", "deployments")!;

const sampleTree: XTree = {
  nodes: [
    {
      kind: "Deployment",
      group: "apps",
      resource: "deployments",
      ns: "default",
      name: "web",
      status: "ok",
      children: [
        {
          kind: "Pod",
          group: "",
          resource: "pods",
          ns: "default",
          name: "web-0",
          status: "ok",
          children: [
            { kind: "Container", name: "app", status: "ok" },
          ],
        },
        {
          kind: "Namespace",
          group: "",
          resource: "namespaces",
          name: "default",
          status: "ok",
        },
        {
          kind: "ServiceAccount",
          name: "missing-res",
          status: "warn",
        },
      ],
    },
  ],
};

function setup(route: Route, cursor?: { ns: string; name: string }) {
  const history = { state: null, pushState() {}, replaceState() {}, back() {}, go() {} };
  const router = createRouter(history, "/ns/default/deployments");
  const navigate = vi.spyOn(router, "navigate");
  let view: ViewHandle | null = null;
  const flash = vi.fn();
  const rememberCursor = vi.fn();
  const env = {
    reg,
    router,
    flash,
    back: vi.fn(),
    setView: (v: ViewHandle | null) => (view = v),
    rememberCursor,
    recallCursor: vi.fn(() => cursor),
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(XRayView as any, { route, res: deployRes });
        },
      }) as any,
    root,
  );
  return { env, root, navigate, flash, rememberCursor, dispose, view: () => view! };
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("document", { hidden: false });
  h.getXRay.mockReset();
  h.openShell.mockReset();
  h.frameProps = null;
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("XRayView", () => {
  it("loads tree, restores cursor, polls with hidden-tab skip, deduplicates unchanged trees, and handles all key actions", async () => {
    const updatedTree: XTree = {
      truncated: true,
      nodes: [
        {
          ...sampleTree.nodes[0]!,
          status: "warn",
        },
      ],
    };
    h.getXRay
      .mockResolvedValueOnce(sampleTree)
      .mockResolvedValueOnce(sampleTree) // unchanged -> skipped
      .mockResolvedValueOnce(updatedTree)
      .mockRejectedValueOnce(new Error("poll failed"));

    const t = setup({ ns: "default", resource: "deployments", name: "web", view: "xray" }, { ns: "", name: "00001" });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.getXRay).toHaveBeenCalledTimes(1);
    expect(h.frameProps.scope).toBe("default/web");
    expect(h.frameProps.extra).toBe("<deployment>");
    expect(h.frameProps.label).toBe("XRay of Deployments default/web");
    // Cursor restored to 00001 (Pod web-0)
    expect(h.frameProps.m.selectedRow()?.name).toBe("00001");

    // Sort action warns
    t.view().act({ action: "sortName", key: "N", desc: "", ctx: "table" } as any, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenCalledWith("the xray keeps its tree order", "warn");

    // On Pod: select -> containers, describe -> describe, yaml -> yaml, logs -> logs, prevLogs -> prevLogs, shell -> openShell
    t.view().act({ action: "select", key: "Enter", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pods", name: "web-0", view: "containers" }, { child: true });

    t.view().act({ action: "describe", key: "d", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pods", name: "web-0", view: "describe" }, { child: true });

    t.view().act({ action: "yaml", key: "y", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pods", name: "web-0", view: "yaml" }, { child: true });

    t.view().act({ action: "logs", key: "l", desc: "", ctx: "pod" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pods", name: "web-0", view: "logs" }, { child: true });

    t.view().act({ action: "prevLogs", key: "p", desc: "", ctx: "pod" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pods", name: "web-0", view: "logs", previous: true }, { child: true });

    t.view().act({ action: "shell", key: "s", desc: "", ctx: "pod" } as any, {} as KeyboardEvent);
    expect(h.openShell).toHaveBeenLastCalledWith(t.env, { ns: "default", resource: "pods", name: "web-0", view: "shell" });

    // Move down to Container "app"
    t.view().act({ action: "down", key: "j", desc: "", ctx: "table" } as any, {} as KeyboardEvent);
    expect(h.frameProps.m.selectedRow()?.name).toBe("00002");

    // On Container: select -> logs with container, describe -> warn container has no object, shell -> openShell with container
    t.view().act({ action: "select", key: "Enter", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "pods", name: "web-0", view: "logs", container: "app" }, { child: true });

    t.view().act({ action: "describe", key: "d", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("a container has no object of its own: l shows its logs", "warn");

    t.view().act({ action: "shell", key: "s", desc: "", ctx: "pod" } as any, {} as KeyboardEvent);
    expect(h.openShell).toHaveBeenLastCalledWith(t.env, { ns: "default", resource: "pods", name: "web-0", view: "shell", container: "app" });

    // Move down to cluster-scoped Namespace node (no ns -> "_")
    t.view().act({ action: "down", key: "j", desc: "", ctx: "table" } as any, {} as KeyboardEvent);
    t.view().act({ action: "describe", key: "d", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "namespaces", name: "default", view: "describe" }, { child: true });

    // Move down to non-resource node ("missing-res")
    t.view().act({ action: "down", key: "j", desc: "", ctx: "table" } as any, {} as KeyboardEvent);
    t.view().act({ action: "describe", key: "d", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("no object on this line", "warn");
    t.view().act({ action: "logs", key: "l", desc: "", ctx: "pod" } as any, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("logs exist only for pods and containers", "warn");
    t.view().act({ action: "shell", key: "s", desc: "", ctx: "pod" } as any, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("a shell exists only for pods and containers", "warn");

    // Move to top (Deployment): select -> describe
    t.view().act({ action: "top", key: "g", desc: "", ctx: "table" } as any, {} as KeyboardEvent);
    t.view().act({ action: "select", key: "Enter", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "deployments", name: "web", view: "describe" }, { child: true });

    // Hidden tab skips poll
    vi.stubGlobal("document", { hidden: true });
    await vi.advanceTimersByTimeAsync(5000);
    expect(h.getXRay).toHaveBeenCalledTimes(1);

    // Visible tab polls (unchanged) then polls again (changed + truncated)
    vi.stubGlobal("document", { hidden: false });
    await vi.advanceTimersByTimeAsync(5000);
    expect(h.getXRay).toHaveBeenCalledTimes(2);

    await vi.advanceTimersByTimeAsync(5000);
    expect(h.getXRay).toHaveBeenCalledTimes(3);
    expect(h.frameProps.bar).toBeTruthy();

    // Poll failure after initial load keeps rows and sets error
    await vi.advanceTimersByTimeAsync(5000);
    expect(h.getXRay).toHaveBeenCalledTimes(4);
    expect(h.frameProps.error).toContain("poll failed");

    t.dispose();
  });

  it("handles whole-resource xray (_xray), empty selection, errors, and unmount during inflight", async () => {
    h.getXRay.mockRejectedValueOnce(new Error("boom"));
    const t = setup({ ns: "_all", resource: "k9w-xray", name: "deployments" });
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.scope).toBe("all");
    expect(h.frameProps.error).toContain("cannot read the xray: boom");

    // Empty selection warnings
    t.view().act({ action: "describe", key: "d", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("no object on this line", "warn");
    t.view().act({ action: "logs", key: "l", desc: "", ctx: "pod" } as any, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("logs exist only for pods and containers", "warn");
    t.view().act({ action: "shell", key: "s", desc: "", ctx: "pod" } as any, {} as KeyboardEvent);
    expect(t.flash).toHaveBeenLastCalledWith("a shell exists only for pods and containers", "warn");

    // Unhandled action is no-op
    t.view().act({ action: "unknown" as any, key: "?", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    t.dispose();

    // Unmount before resolve / reject
    let resFn!: (v: unknown) => void;
    let rejFn!: (e: unknown) => void;
    h.getXRay.mockImplementationOnce(() => new Promise((r) => (resFn = r)));
    const t2 = setup({ ns: "_", resource: "k9w-xray", name: "deployments" });
    expect(h.frameProps.label).toBe("XRay of Deployments ");
    t2.dispose();
    resFn(sampleTree);
    await vi.advanceTimersByTimeAsync(10);

    h.getXRay.mockImplementationOnce(() => new Promise((_r, j) => (rejFn = j)));
    const t3 = setup({ ns: "_", resource: "k9w-xray", name: "deployments" });
    t3.dispose();
    rejFn(new Error("late"));
    await vi.advanceTimersByTimeAsync(10);
  });

  it("loads without a saved cursor and resolves core-group nodes whose group field is omitted", async () => {
    h.getXRay.mockResolvedValueOnce({
      nodes: [{ kind: "Namespace", resource: "namespaces", name: "kube-system", status: "ok" }],
    });
    const t = setup({ ns: "_", resource: "k9w-xray", name: "deployments" });
    await vi.advanceTimersByTimeAsync(10);
    t.view().act({ action: "describe", key: "d", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "namespaces", name: "kube-system", view: "describe" }, { child: true });
    t.dispose();
  });

  it("focuses the target pod, reports rowState colours, and handles Enter on Node, forbidden Node, Service, and ancestors", async () => {
    const podTree: XTree = {
      nodes: [
        {
          kind: "Deployment",
          group: "apps",
          resource: "deployments",
          ns: "default",
          name: "web",
          status: "1/1 ready",
          children: [
            {
              kind: "ReplicaSet",
              group: "apps",
              resource: "replicasets",
              ns: "default",
              name: "web-rs",
              status: "1/1 ready",
              children: [
                {
                  kind: "Pod",
                  resource: "pods",
                  ns: "default",
                  name: "web-rs-0",
                  status: "Running",
                  focus: true,
                  children: [
                    { kind: "Container", name: "main", status: "running", image: "nginx:1.27", restarts: 2 },
                    { kind: "Node", resource: "nodes", name: "node-1", status: "Ready" },
                    { kind: "Node", name: "node-denied" },
                    { kind: "Service", resource: "services", ns: "default", name: "web-svc", status: "ClusterIP" },
                    { kind: "ConfigMap", resource: "configmaps", ns: "default", name: "app-cm" },
                  ],
                },
              ],
            },
          ],
        },
      ],
    };
    h.getXRay.mockResolvedValueOnce(podTree);
    const t = setup({ ns: "default", resource: "pods", name: "web-rs-0", view: "xray" });
    await vi.advanceTimersByTimeAsync(10);

    // Cursor lands on focused Pod (row 2)
    expect(h.frameProps.sortable).toBe(false);
    const keys: string[] = h.frameProps.m.keys();
    expect(h.frameProps.m.selectedKey()).toBe(keys[2]);

    // rowState callback colours healthy workloads/nodes/services normal and refs/forbidden nodes dim
    expect(keys.map((k) => h.frameProps.rowState(k))).toEqual([
      "st-ok", // Deployment 1/1 ready
      "st-ok", // ReplicaSet 1/1 ready
      "st-ok", // Pod Running
      "st-ok", // Container running
      "st-ok", // Node Ready
      "st-done", // forbidden Node
      "st-ok", // Service ClusterIP
      "st-done", // ConfigMap ref
    ]);

    // Move up to ancestor ReplicaSet and press Enter -> describe
    t.view().act({ action: "up", key: "k", desc: "", ctx: "table" } as any, {} as KeyboardEvent);
    t.view().act({ action: "select", key: "Enter", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "replicasets", name: "web-rs", view: "describe" }, { child: true });

    // Move to openable Node (row 4) and press Enter -> describe node (cluster-scoped "_")
    h.frameProps.m.moveTo(4);
    t.view().act({ action: "select", key: "Enter", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "_", resource: "nodes", name: "node-1", view: "describe" }, { child: true });

    // Move to forbidden Node (row 5) and press Enter -> warns, does not open logs or describe
    t.navigate.mockClear();
    h.frameProps.m.moveTo(5);
    t.view().act({ action: "select", key: "Enter", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.navigate).not.toHaveBeenCalled();
    expect(t.flash).toHaveBeenLastCalledWith("no access to this node", "warn");

    // Move to Service (row 6) and press Enter -> describe service
    h.frameProps.m.moveTo(6);
    t.view().act({ action: "select", key: "Enter", desc: "", ctx: "res" } as any, {} as KeyboardEvent);
    expect(t.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "services", name: "web-svc", view: "describe" }, { child: true });

    // Single-object XRay does not bind nsKeys; whole-resource XRay does.
    expect(t.view().ctxs).not.toContain("nsKeys");
    t.dispose();

    h.getXRay.mockResolvedValueOnce({ nodes: [] });
    const whole = setup({ ns: "default", resource: "k9w-xray", name: "deployments" });
    await vi.advanceTimersByTimeAsync(10);
    expect(whole.view().ctxs).toContain("nsKeys");
    whole.view().act({ action: "nsFav" } as any, { key: "0" } as KeyboardEvent);
    expect(whole.navigate).toHaveBeenLastCalledWith({ ns: "_all", resource: "k9w-xray", name: "deployments" });
    whole.view().act({ action: "nsFav" } as any, { key: "1" } as KeyboardEvent);
    expect(whole.navigate).toHaveBeenLastCalledWith({ ns: "default", resource: "k9w-xray", name: "deployments" });
    whole.view().act({ action: "nsFav" } as any, { key: "9" } as KeyboardEvent);
    expect(whole.flash).toHaveBeenLastCalledWith("no namespace on <9>", "warn");
    whole.dispose();
  });
});

describe("XRayView: retry, hidden page, favourites", () => {
  const act = (t: ReturnType<typeof setup>, action: string, key = "") => t.view().act({ action } as any, { key } as KeyboardEvent);

  it("reads the tree again on retry, and keeps the rows it has when a refresh fails", async () => {
    h.getXRay.mockRejectedValueOnce(new Error("boom")).mockRejectedValueOnce(new Error("still")).mockResolvedValueOnce(sampleTree);
    const t = setup({ ns: "default", resource: "deployments", name: "web", view: "xray" });
    await vi.advanceTimersByTimeAsync(10);
    act(t, "retry");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toContain("still");
    expect(h.frameProps.retryKey).toBe(true);
    expect(h.frameProps.problem?.title).toContain("still");
    h.frameProps.onRetry();
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.error).toBeNull();
    const rows = h.frameProps.m.total();
    expect(rows).toBeGreaterThan(1);
    expect(h.frameProps.rowState("nope")).toBeUndefined();

    // Retry with rows on screen keeps them while reading.
    h.getXRay.mockReturnValueOnce(new Promise(() => {}));
    act(t, "retry");
    expect(h.frameProps.m.total()).toBe(rows);
    t.dispose();
  });

  it("aborts the read while the page is hidden and reads again when it is shown", async () => {
    const listeners: (() => void)[] = [];
    const doc = { hidden: false, addEventListener: (_: string, f: () => void) => listeners.push(f), removeEventListener: vi.fn() };
    vi.stubGlobal("document", doc);
    h.getXRay.mockReturnValue(new Promise(() => {}));
    const t = setup({ ns: "default", resource: "deployments", name: "web", view: "xray" });
    const signal = () => h.getXRay.mock.calls.at(-1)![3].signal as AbortSignal;
    const first = signal();
    doc.hidden = true;
    for (const f of listeners) f();
    expect(first.aborted).toBe(true);
    doc.hidden = false;
    for (const f of listeners) f();
    expect(h.getXRay).toHaveBeenCalledTimes(2);
    expect(signal().aborted).toBe(false);
    t.dispose();
  });

  it("switches the namespace of a whole-resource xray with the number keys only", async () => {
    h.getXRay.mockResolvedValue(sampleTree);
    const one = setup({ ns: "default", resource: "deployments", name: "web", view: "xray" });
    await vi.advanceTimersByTimeAsync(10);
    act(one, "nsFav", "0");
    expect(one.navigate).not.toHaveBeenCalled();
    one.dispose();

    const all = setup({ ns: "_all", resource: "k9w-xray", name: "deployments" });
    await vi.advanceTimersByTimeAsync(10);
    act(all, "nsFav", "0");
    expect(all.navigate).toHaveBeenLastCalledWith({ ns: "_all", resource: "k9w-xray", name: "deployments" });
    act(all, "nsFav", "9");
    expect(all.flash).toHaveBeenLastCalledWith("no namespace on <9>", "warn");
    act(all, "sortName");
    expect(all.flash).toHaveBeenLastCalledWith("the xray keeps its tree order", "warn");
    all.dispose();
  });
});

describe("XRayView: a retry while a read is out", () => {
  it("drops the answer of the read it replaced", async () => {
    vi.stubGlobal("document", { activeElement: null, hidden: false, visibilityState: "visible", getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} });
    const answers: ((v: unknown) => void)[] = [];
    h.getXRay.mockReset().mockImplementation(() => new Promise((r) => answers.push(r)));
    const t = setup({ ns: "default", resource: "deployments", name: "web", view: "xray" });
    await vi.advanceTimersByTimeAsync(10);
    h.frameProps.onRetry();
    await vi.advanceTimersByTimeAsync(10);
    expect(answers).toHaveLength(2);
    answers[0]!(sampleTree);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.m.total()).toBe(0);
    answers[1]!(sampleTree);
    await vi.advanceTimersByTimeAsync(10);
    expect(h.frameProps.m.total()).toBeGreaterThan(0);
    t.dispose();
    vi.unstubAllGlobals();
  });
});
