// Mounts the real ShellView and ContainersList (src/test/renderer.ts).
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRouter } from "../router";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { EnvCtx, type Env } from "./env";
import { ShellView } from "./ShellView";
import { ContainersList, openShell } from "./TableView";
import { createTerminalManager, setTerminalsForTest } from "../term/sessions";

const h = vi.hoisted(() => ({
  gets: [] as { background?: boolean }[],
  containers: ["app"],
  pick: undefined as ((v: string) => void) | undefined,
}));
vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getObjectJson: async (_path: string, o: { background?: boolean } = {}) => {
    h.gets.push(o);
    return { object: { spec: { containers: h.containers.map((name) => ({ name })) } } };
  },
}));
vi.mock("../term/xterm", () => ({
  createTerm: () => ({
    term: { cols: 80, rows: 24, options: {}, focus() {}, blur() {}, write() {}, attachCustomKeyEventHandler() {}, onData() {}, onBinary() {}, onResize() {} },
    fit() {},
    dispose() {},
    retheme() {},
  }),
}));
vi.mock("../theme", () => ({ activeTheme: () => "dark" }));
vi.mock("../components/Frame", () => ({ Frame: (p: { children: unknown }) => p.children, Banner: () => null }));
vi.mock("../components/Picker", () => ({ Picker: (p: { onPick: (v: string) => void }) => ((h.pick = p.onPick), null) }));
vi.mock("../table/VirtualTable", () => ({ VirtualTable: () => null, GRID_ID: "main-grid" }));

const tick = () => vi.advanceTimersByTimeAsync(50);

function setup(url: string) {
  const [path, query] = url.split("?");
  const history = { state: null, pushState() {}, replaceState() {}, back() {}, go() {} };
  const router = createRouter(history, path!, query ? "?" + query : "");
  const execs: { ns: string; pod: string; container: string }[] = [];
  let diff: (() => void) | undefined;
  const back = vi.fn();
  const env = {
    router,
    me: { features: { exec: true } },
    ws: {
      openStream: (open: (typeof execs)[number]) => (execs.push(open), { id: "1", sendData() {}, resize() {}, close() {} }),
      subscribe: (_g: string, _n: string, on: (f: { t: string }) => void) => ((diff = () => on({ t: "diff" })), () => {}),
    },
    back,
    flash() {},
    setView() {},
    rememberCursor() {},
    recallCursor: () => undefined,
  } as unknown as Env;
  // The shell route hands over to a terminal tab: its streams go through the manager's socket.
  setTerminalsForTest(
    createTerminalManager({
      client: () => ({ openStream: (o: any, hd: any) => (env as any).ws.openStream(o, hd), start() {}, stop() {}, sessionReplaced() {} }),
      loadXterm: () => import("../term/xterm"),
      makeHost: () => null,
      park() {},
      stepUp: async () => false,
      storage: () => null,
      base: "",
    }),
  );
  const root = createNode("root");
  const mount = (view: (p: { route: any }) => unknown) =>
    render(
      () =>
        createComponent(EnvCtx.Provider as any, {
          value: env,
          get children() {
            return createComponent(view as any, { route: router.route() });
          },
        }) as any,
      root,
    );
  return { env, root, execs, back, mount, diff: () => diff!() };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.gets.length = 0;
  h.containers = ["app"];
  vi.stubGlobal("document", { activeElement: null, getElementById: () => null, querySelector: () => null, addEventListener() {}, removeEventListener() {} });
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      disconnect() {}
    },
  );
  vi.stubGlobal("cancelAnimationFrame", () => {});
});
afterEach(() => {
  setTerminalsForTest(undefined);
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("shell view", () => {
  for (const url of ["/ns/default/pods/web-0/shell?c=app", "/ns/default/pods/web-0/shell"]) {
    it(`asks before running a shell opened by URL: ${url}`, async () => {
      const t = setup(url);
      const dispose = t.mount(ShellView);
      await tick();
      expect(t.execs).toEqual([]);
      expect(textOf(t.root)).toContain("namespace default, pod web-0, container app?");
      findAll(t.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
      await tick();
      expect(t.execs).toMatchObject([{ ns: "default", pod: "web-0", container: "app" }]);
      dispose();
    });
  }

  it("cancelling goes back and runs nothing", async () => {
    const t = setup("/ns/default/pods/web-0/shell?c=app");
    const dispose = t.mount(ShellView);
    await tick();
    const cancel = findAll(t.root, "button").find((b) => textOf(b).includes("Cancel"))!;
    // Solid delegates click handlers; the renderer keeps them as props.
    cancel.props.onClick();
    expect(t.back).toHaveBeenCalled();
    expect(t.execs).toEqual([]);
    dispose();
  });

  it("starts at once after the shell key, and only that once", async () => {
    const t = setup("/ns/default/pods");
    openShell(t.env, { ns: "default", resource: "pods", name: "web-0", view: "shell" });
    let dispose = t.mount(ShellView);
    await tick();
    expect(t.execs).toHaveLength(1);
    dispose();
    dispose = t.mount(ShellView); // a history step back to the same route
    await tick();
    expect(t.execs).toHaveLength(1);
    dispose();
  });

  it("starts at once after a container pick", async () => {
    h.containers = ["a", "b"];
    const t = setup("/ns/default/pods/web-0/shell");
    const dispose = t.mount(ShellView);
    await tick();
    expect(t.execs).toEqual([]);
    h.pick!("b"); // the harness remounts the view on the new route, as the app does
    await tick();
    expect(t.execs).toMatchObject([{ container: "b" }]);
    dispose();
  });
});

describe("containers view", () => {
  it("marks the re-reads the watch triggers as background", async () => {
    const t = setup("/ns/default/pods/web-0/containers");
    const dispose = t.mount(ContainersList);
    await tick();
    t.diff();
    await vi.advanceTimersByTimeAsync(1_000);
    expect(h.gets).toEqual([
      { background: false, signal: expect.any(AbortSignal) },
      { background: true, signal: expect.any(AbortSignal) },
    ]);
    dispose();
  });
});
