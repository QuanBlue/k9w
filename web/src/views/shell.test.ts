// The /shell and /debug routes: they choose the container, ask when opened by a link, then open a
// terminal tab (term/sessions.ts) and hand over to the terminal area. What a running terminal does
// is tested in term/sessions.test.ts and views/terminals.test.ts.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRouter, formatRoute } from "../router";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { armDebug, armShell, type DebugLaunch } from "../writes";
import { EnvCtx, type Env } from "./env";
import { ShellView, TERMINALS_ROUTE } from "./ShellView";
import { createTerminalManager, setTerminalsForTest, type TerminalManager } from "../term/sessions";

const h = vi.hoisted(() => ({
  getObjectJson: vi.fn(),
  pickerProps: undefined as any,
  title: undefined as any,
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getObjectJson: (...a: unknown[]) => h.getObjectJson(...a),
}));
vi.mock("../term/xterm", () => ({
  createTerm: () => ({
    term: { cols: 80, rows: 24, options: {}, focus() {}, blur() {}, write() {}, attachCustomKeyEventHandler() {}, onData() {}, onBinary() {}, onResize() {} },
    fit() {},
    write() {},
    handleKey: () => true,
    dispose() {},
    retheme() {},
  }),
}));
vi.mock("../components/Frame", () => ({
  Frame: (p: { title?: unknown; children: unknown }) => ((h.title = p.title), p.children),
  Banner: (p: { children: unknown }) => p.children,
}));
vi.mock("../components/Picker", () => ({
  Picker: (p: any) => ((h.pickerProps = p), null),
}));

const debugFeatures = { enabled: true, node: true, images: [{ image: "busybox:1.36", description: "basic shell tools" }], profiles: ["general" as const] };

function setup(url: string, opts: { exec?: boolean; armed?: boolean; debugSpec?: DebugLaunch; debug?: typeof debugFeatures; max?: number; cluster?: string; pre?: (m: TerminalManager) => void } = {}) {
  const [path, query] = url.split("?");
  const history = { state: null, pushState() {}, replaceState: vi.fn(), back() {}, go() {} };
  const router = createRouter(history, path!, query ? "?" + query : "");
  if (opts.armed) armShell(formatRoute(router.route()));
  if (opts.debugSpec) armDebug(formatRoute(router.route()), opts.debugSpec);
  const openStream = vi.fn((_o: unknown, _h: unknown) => ({ id: "1", sendData() {}, resize() {}, close() {} }));
  const clients: string[] = [];
  const m: TerminalManager = createTerminalManager({
    client: (c) => (clients.push(c), { openStream, start() {}, stop() {}, sessionReplaced() {} }),
    loadXterm: () => import("../term/xterm"),
    makeHost: () => null,
    park() {},
    stepUp: async () => false,
    storage: () => null,
    base: "",
  });
  const flash = vi.fn();
  m.configure({ username: "u", maxSessions: opts.max ?? 8, flash });
  setTerminalsForTest(m);
  opts.pre?.(m);
  const back = vi.fn();
  // The harness would mount ShellView again on the terminal route; the app shows the terminal area there.
  const navigate = vi.spyOn(router, "navigate").mockImplementation(() => {});
  const env = {
    router,
    me: { clusterId: opts.cluster ?? "default", features: { exec: opts.exec ?? true, debug: opts.debug } },
    back,
    flash,
    setView() {},
  } as unknown as Env;
  const root = createNode("root");
  const dispose = render(
    () =>
      createComponent(EnvCtx.Provider as any, {
        value: env,
        get children() {
          return createComponent(ShellView as any, { route: router.route() });
        },
      }) as any,
    root,
  );
  return { m, env, root, back, flash, openStream, navigate, clients, dispose };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.getObjectJson.mockReset();
  h.pickerProps = undefined;
  vi.stubGlobal("document", { activeElement: null, getElementById: () => null, querySelector: () => null, addEventListener() {}, removeEventListener() {} });
});
afterEach(() => {
  setTerminalsForTest(undefined);
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const tick = () => vi.advanceTimersByTimeAsync(20);

describe("ShellView (the shell and debug routes)", () => {
  it("refuses with the shell feature off: flash, back, and no tab", async () => {
    const t = setup("/ns/default/pods/web-0/shell?c=app", { exec: false });
    await tick();
    expect(t.flash).toHaveBeenCalledWith("shell is disabled on this server (features.exec is false)", "err");
    expect(t.back).toHaveBeenCalled();
    expect(textOf(t.root)).toContain("Shell is disabled");
    expect(t.m.tabs()).toHaveLength(0);
    t.dispose();
  });

  it("opens a new tab at once after the shell key and replaces the route with the terminal area", async () => {
    const t = setup("/ns/default/pods/web-0/shell?c=app", { armed: true });
    await tick();
    expect(t.m.tabs()).toHaveLength(1);
    expect(t.m.tabs()[0]!.target).toEqual({ cluster: "default", mode: "shell", ns: "default", pod: "web-0", container: "app" });
    expect(t.openStream.mock.calls[0]?.[0]).toMatchObject({ op: "exec", ns: "default", pod: "web-0", container: "app", command: ["/bin/sh", "-c", expect.any(String), "k9w", "web-0"] });
    expect(t.navigate).toHaveBeenCalledWith(TERMINALS_ROUTE, { replace: true });
    expect(t.back).not.toHaveBeenCalled();
    t.dispose();
    // The tab outlives the route.
    expect(t.m.tabs()[0]!.state()).toBe("starting");
  });

  it("asks first when opened by a link; Cancel goes back, Open opens the tab", async () => {
    const t = setup("/ns/default/pods/web-0/shell?c=app");
    await tick();
    expect(t.openStream).not.toHaveBeenCalled();
    expect(textOf(t.root)).toContain("namespace default, pod web-0, container app?");
    findAll(t.root, "button").find((b) => textOf(b).includes("Cancel"))!.props.onClick();
    expect(t.back).toHaveBeenCalled();
    t.dispose();

    const t2 = setup("/ns/default/pods/web-0/shell?c=app");
    await tick();
    findAll(t2.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await tick();
    expect(t2.openStream).toHaveBeenCalledTimes(1);
    expect(t2.m.tabs()).toHaveLength(1);
    t2.dispose();
  });

  it("resolves the container: lookup failure, no containers, several (picker), and a pick", async () => {
    h.getObjectJson.mockRejectedValueOnce(new Error("not found"));
    const t1 = setup("/ns/default/pods/web-0/shell");
    await tick();
    expect(t1.flash).toHaveBeenCalledWith("not found", "err");
    expect(t1.back).toHaveBeenCalled();
    t1.dispose();

    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [] } } });
    const t2 = setup("/ns/_/pods/web-0/shell");
    await tick();
    expect(textOf(t2.root)).toContain("(default)");
    t2.dispose();

    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [{ name: "a" }], ephemeralContainers: [{ name: "dbg" }] } } });
    const te = setup("/ns/default/pods/web-0/shell");
    await tick();
    expect(h.pickerProps.items).toContainEqual({ value: "dbg", label: "dbg", note: "(ephemeral)" });
    te.dispose();

    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [{ name: "a" }, { name: "b" }] } } });
    const t3 = setup("/ns/default/pods/web-0/shell");
    await tick();
    expect(h.pickerProps.title).toBe("Containers(web-0)");
    expect(h.pickerProps.items).toHaveLength(2);
    h.pickerProps.onCancel();
    expect(t3.back).toHaveBeenCalled();
    t3.dispose();

    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [{ name: "a" }, { name: "b" }] } } });
    const t4 = setup("/ns/default/pods/web-0/shell");
    await tick();
    h.pickerProps.onPick("b");
    await tick();
    expect(t4.openStream.mock.calls[0]?.[0]).toMatchObject({ op: "exec", container: "b" });
    expect(t4.navigate).toHaveBeenCalledWith(TERMINALS_ROUTE, { replace: true });
    t4.dispose();

    // Unmounted before the lookup answers: nothing happens.
    let res!: (v: unknown) => void;
    h.getObjectJson.mockImplementationOnce(() => new Promise((r) => (res = r)));
    const t5 = setup("/ns/default/pods/web-0/shell");
    t5.dispose();
    res({ object: { spec: { containers: [{ name: "a" }] } } });
    await tick();
    expect(t5.m.tabs()).toHaveLength(0);
  });

  it("opens a debug tab from the armed spec, on the route's cluster", async () => {
    const spec: DebugLaunch = { op: "debug", mode: "node", node: "node-1", image: "busybox:1.36", profile: "general" };
    const t = setup("/c/lab/ns/_/nodes/node-1/debug", { debug: debugFeatures, debugSpec: spec, cluster: "lab" });
    await tick();
    expect(t.m.tabs()[0]!.target).toEqual({ cluster: "lab", mode: "node", node: "node-1", image: "busybox:1.36", profile: "general" });
    expect(t.clients).toEqual(["lab"]);
    expect(t.openStream.mock.calls[0]?.[0]).toEqual({ ...spec, cols: 80, rows: 24 });
    expect(t.navigate).toHaveBeenCalledWith(TERMINALS_ROUTE, { replace: true });
    t.dispose();
  });

  it("refuses a debug route that was not armed, or with debug off", async () => {
    const t = setup("/ns/default/pods/web-0/debug", { debug: debugFeatures });
    await tick();
    expect(t.openStream).not.toHaveBeenCalled();
    expect(t.back).toHaveBeenCalled();
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("Shift-d"), "warn");
    t.dispose();

    const t2 = setup("/ns/default/pods/web-0/debug", { debugSpec: { op: "debug", mode: "ephemeral", ns: "default", pod: "web-0", image: "busybox:1.36", profile: "general" } });
    await tick();
    expect(t2.flash).toHaveBeenCalledWith(expect.stringContaining("debug containers are disabled"), "err");
    expect(t2.m.tabs()).toHaveLength(0);
    t2.dispose();
  });

  it("goes back when the terminal limit is reached, with the reason in the flash", async () => {
    const t = setup("/ns/default/pods/web-0/shell?c=app", { armed: true, max: 1, pre: (m) => void m.open({ cluster: "default", mode: "shell", ns: "default", pod: "other", container: "x" }) });
    await tick();
    expect(t.m.tabs()).toHaveLength(1);
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("too many terminals: at most 1"), "warn");
    expect(t.back).toHaveBeenCalled();
    t.dispose();
  });
});

describe("ShellView: the keys of an ended or refused start", () => {
  it("goes back on Esc and on no other key", () => {
    const t = setup("/ns/shop/pods/web-1/shell?container=app", { exec: false });
    let view: { ctxs: readonly string[]; helpTitle: string; act: (b: unknown) => unknown } | undefined;
    t.dispose();
    const root = createNode("root");
    const env = { ...t.env, setView: (v: typeof view) => (view = v) } as unknown as Env;
    const router = createRouter({ state: null, pushState() {}, replaceState() {}, back() {}, go() {} }, "/ns/shop/pods/web-1/shell", "?container=app");
    const dispose = render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            return createComponent(ShellView as any, { route: router.route() });
          },
        }) as any,
      root,
    );
    expect(view!.ctxs).toEqual(["global", "ended"]);
    expect(view!.helpTitle).toBe("Shell");
    expect(h.title).toMatchObject({ name: "Shell", scope: "shop/web-1" });
    t.back.mockClear();
    view!.act({ action: "select" });
    expect(t.back).not.toHaveBeenCalled();
    view!.act({ action: "escape" });
    expect(t.back).toHaveBeenCalledTimes(1);
    dispose();
  });
});
