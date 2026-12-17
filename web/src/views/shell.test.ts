import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createEffect, createSignal } from "solid-js";
import { createRouter, formatRoute } from "../router";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { armDebug, armShell, type DebugLaunch } from "../writes";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { ShellView } from "./ShellView";
import type { StreamFrame } from "../ws/protocol";

const [themeSig, setThemeSig] = createSignal("dark");

const h = vi.hoisted(() => ({
  getObjectJson: vi.fn(),
  requestStepUp: vi.fn(),
  xtermThrows: false,
  termMocks: {
    cols: 80,
    rows: 24,
    options: {} as Record<string, unknown>,
    focus: vi.fn(),
    blur: vi.fn(),
    write: vi.fn(),
    keyHandler: undefined as ((e: KeyboardEvent) => boolean) | undefined,
    dataHandler: undefined as ((d: string) => void) | undefined,
    binaryHandler: undefined as ((d: string) => void) | undefined,
    resizeHandler: undefined as ((r: { cols: number; rows: number }) => void) | undefined,
    fit: vi.fn(),
    handleKey: vi.fn(() => true),
    dispose: vi.fn(),
    retheme: vi.fn(),
    createTermArgs: undefined as unknown[] | undefined,
  },
  pickerProps: undefined as any,
  frameTitle: undefined as any,
  roCallback: undefined as (() => void) | undefined,
  roDisconnect: vi.fn(),
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  getObjectJson: (...a: unknown[]) => h.getObjectJson(...a),
}));

vi.mock("../auth/stepup", () => ({
  requestStepUp: (...a: unknown[]) => h.requestStepUp(...a),
}));

vi.mock("../term/xterm", () => ({
  get then() {
    if (!h.xtermThrows) return undefined;
    return (_res: unknown, rej: (e: unknown) => void) => rej(new Error("xterm chunk failed"));
  },
  createTerm: (...args: unknown[]) => {
    h.termMocks.createTermArgs = args;
    return {
      term: {
        cols: h.termMocks.cols,
        rows: h.termMocks.rows,
        options: h.termMocks.options,
        focus: h.termMocks.focus,
        blur: h.termMocks.blur,
        write: h.termMocks.write,
        attachCustomKeyEventHandler: (fn: (e: KeyboardEvent) => boolean) => (h.termMocks.keyHandler = fn),
        onData: (fn: (d: string) => void) => (h.termMocks.dataHandler = fn),
        onBinary: (fn: (d: string) => void) => (h.termMocks.binaryHandler = fn),
        onResize: (fn: (r: { cols: number; rows: number }) => void) => (h.termMocks.resizeHandler = fn),
      },
      fit: h.termMocks.fit,
      write: h.termMocks.write,
      handleKey: h.termMocks.handleKey,
      dispose: h.termMocks.dispose,
      retheme: h.termMocks.retheme,
    };
  },
}));

vi.mock("../theme", () => ({ activeTheme: () => themeSig() }));
vi.mock("../components/Frame", () => ({
  Frame: (p: { title?: any; children: unknown }) => {
    createEffect(() => {
      h.frameTitle = p.title;
      void p.title?.name;
      void p.title?.scope;
      void p.title?.count;
      void p.title?.hint;
    });
    return p.children;
  },
  Banner: (p: { children: unknown }) => p.children,
}));
vi.mock("../components/Picker", () => ({
  Picker: (p: any) => ((h.pickerProps = p), null),
}));

function setup(
  url: string,
  opts: {
    exec?: boolean;
    armed?: boolean;
    debugSpec?: DebugLaunch;
    debugFeatures?: { enabled: boolean; node: boolean; images: { image: string; description: string }[]; profiles: ("general" | "baseline" | "restricted" | "netadmin" | "sysadmin")[] };
  } = {},
) {
  const [path, query] = url.split("?");
  const history = { state: null, pushState() {}, replaceState() {}, back() {}, go() {} };
  const router = createRouter(history, path!, query ? "?" + query : "");
  if (opts.armed) armShell(formatRoute(router.route()));
  if (opts.debugSpec) armDebug(formatRoute(router.route()), opts.debugSpec);
  let streamCbs: { onFrame: (f: StreamFrame) => void; onData: (b: Uint8Array) => void; onReconnect: () => unknown } | undefined;
  const sendData = vi.fn();
  const resize = vi.fn();
  const close = vi.fn();
  const openStream = vi.fn((_open: unknown, cbs: typeof streamCbs) => {
    streamCbs = cbs;
    return { id: "1", sendData, resize, close };
  });
  const back = vi.fn();
  const flash = vi.fn();
  let view: ViewHandle | null = null;
  const env = {
    router,
    me: { features: { exec: opts.exec ?? true, debug: opts.debugFeatures } },
    ws: { openStream },
    back,
    flash,
    setView: (v: ViewHandle | null) => (view = v),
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
  return {
    env,
    root,
    back,
    flash,
    openStream,
    sendData,
    resize,
    close,
    dispose,
    cbs: () => streamCbs!,
    view: () => view!,
  };
}

beforeEach(() => {
  vi.useFakeTimers();
  setThemeSig("dark");
  h.xtermThrows = false;
  h.getObjectJson.mockReset();
  h.requestStepUp.mockReset();
  h.termMocks.focus.mockReset();
  h.termMocks.blur.mockReset();
  h.termMocks.write.mockReset();
  h.termMocks.fit.mockReset();
  h.termMocks.handleKey.mockReset().mockReturnValue(true);
  h.termMocks.createTermArgs = undefined;
  h.termMocks.dispose.mockReset();
  h.termMocks.retheme.mockReset();
  h.termMocks.keyHandler = undefined;
  h.termMocks.dataHandler = undefined;
  h.termMocks.binaryHandler = undefined;
  h.termMocks.resizeHandler = undefined;
  h.pickerProps = undefined;
  h.roDisconnect.mockReset();
  vi.stubGlobal("document", { activeElement: null, getElementById: () => null, querySelector: () => null, addEventListener() {}, removeEventListener() {} });
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(cb: () => void) {
        h.roCallback = cb;
      }
      observe() {}
      disconnect = h.roDisconnect;
    },
  );
  vi.stubGlobal("requestAnimationFrame", (fn: () => void) => {
    fn();
    return 1;
  });
  vi.stubGlobal("cancelAnimationFrame", () => {});
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("ShellView full coverage", () => {
  it("handles disabled exec feature", async () => {
    const t = setup("/ns/default/pods/web-0/shell?c=app", { exec: false });
    await vi.advanceTimersByTimeAsync(10);
    expect(t.flash).toHaveBeenCalledWith("shell is disabled on this server (features.exec is false)", "err");
    expect(t.back).toHaveBeenCalled();
    expect(textOf(t.root)).toContain("Shell is disabled");
    t.dispose();
  });

  it("handles terminal I/O, exit chord, resize observer, live theme switch, and act keys", async () => {
    const t = setup("/ns/default/pods/web-0/shell?c=app", { armed: true });
    await vi.advanceTimersByTimeAsync(20);
    expect(t.openStream).toHaveBeenCalledTimes(1);
    expect(t.openStream.mock.calls[0]?.[0]).toMatchObject({
      op: "exec",
      ns: "default",
      pod: "web-0",
      container: "app",
      command: ["/bin/sh", "-c", expect.any(String), "k9w", "web-0"],
    });

    // Data in and out
    t.cbs().onData(new Uint8Array([65]));
    expect(h.termMocks.write).toHaveBeenCalledWith(new Uint8Array([65]));
    expect(t.cbs().onReconnect()).toBeNull();

    h.termMocks.dataHandler!("ls\n");
    expect(t.sendData).toHaveBeenCalledWith("ls\n");
    h.termMocks.binaryHandler!("AB");
    expect(t.sendData).toHaveBeenCalledWith(new Uint8Array([65, 66]));
    h.termMocks.resizeHandler!({ cols: 100, rows: 30 });
    expect(t.resize).toHaveBeenCalledWith(100, 30);

    // ResizeObserver triggers fit
    h.roCallback!();
    expect(h.termMocks.fit).toHaveBeenCalled();

    // Live theme switch
    setThemeSig("light");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.termMocks.retheme).toHaveBeenCalled();

    // Custom key event handler: non-exit key delegates to handleKey; exit key prevents default and backs on keydown only
    const preventDefault = vi.fn();
    expect(h.termMocks.keyHandler!({ key: "a", ctrlKey: false, shiftKey: false, altKey: false, metaKey: false, type: "keydown", preventDefault } as any)).toBe(true);
    expect(h.termMocks.handleKey).toHaveBeenCalledTimes(1);
    h.termMocks.handleKey.mockReturnValueOnce(false);
    expect(h.termMocks.keyHandler!({ key: "Tab", ctrlKey: false, shiftKey: false, altKey: false, metaKey: false, type: "keydown", preventDefault } as any)).toBe(false);
    expect(h.termMocks.createTermArgs?.[1]).toMatchObject({ context: "container", targetKey: expect.stringContaining("exec:default/web-0:app") });
    expect(h.termMocks.keyHandler!({ key: "x", ctrlKey: true, shiftKey: true, altKey: false, metaKey: false, type: "keyup", preventDefault } as any)).toBe(false);
    expect(t.back).not.toHaveBeenCalled();
    expect(h.termMocks.keyHandler!({ key: "x", ctrlKey: true, shiftKey: true, altKey: false, metaKey: false, type: "keydown", preventDefault } as any)).toBe(false);
    expect(t.back).toHaveBeenCalledTimes(1);

    // act: escape while running focuses term; leave goes back; other action ignored
    h.termMocks.focus.mockReset();
    t.view().act({ action: "escape", key: "Escape", desc: "", ctx: "shell" } as any, {} as KeyboardEvent);
    expect(h.termMocks.focus).toHaveBeenCalled();
    t.view().act({ action: "leave", key: "", desc: "", ctx: "shell" } as any, {} as KeyboardEvent);
    expect(t.back).toHaveBeenCalledTimes(2);
    t.view().act({ action: "noop" as any, key: "", desc: "", ctx: "shell" } as any, {} as KeyboardEvent);

    // Non-err/non-exit frame ignored
    t.cbs().onFrame({ id: "1", t: "open" } as any);
    // Exit frame goes straight back
    t.cbs().onFrame({ id: "1", t: "exit", code: 0 } as any);
    expect(t.back).toHaveBeenCalledTimes(3);

    t.dispose();
    expect(h.termMocks.dispose).toHaveBeenCalled();
    // The resize observer is let go on unmount (it is made after an await).
    expect(h.roDisconnect).toHaveBeenCalledTimes(1);
  });

  it("handles all stream error reasons and step-up flow", async () => {
    const cases: { reason: string; message: string; code?: number; expectMsg: string }[] = [
      { reason: "feature_disabled", message: "", expectMsg: "shell is disabled on this server (features.exec is false)" },
      { reason: "disconnected", message: "", expectMsg: "session ended: connection to the server was lost" },
      { reason: "idle_timeout", message: "", expectMsg: "session closed by the server: no input for too long (idle timeout)" },
      { reason: "access_removed", message: "revoked", expectMsg: "shell closed: revoked" },
      { reason: "max_lifetime", message: "too old", expectMsg: "too old" },
      { reason: "access_unverified", message: "unverified", expectMsg: "unverified" },
      { reason: "too_many_shells", message: "limit reached", expectMsg: "limit reached" },
      { reason: "", message: 'exec: "/bin/sh": executable file not found', expectMsg: "no shell in this container: /bin/sh was not found" },
      { reason: "", message: "some other error", code: 500, expectMsg: "some other error" },
    ];

    for (const c of cases) {
      const t = setup("/ns/default/pods/web-0/shell?c=app", { armed: true });
      await vi.advanceTimersByTimeAsync(20);
      t.cbs().onFrame({ id: "1", t: "err", code: c.code ?? 400, reason: c.reason, message: c.message } as any);
      await vi.advanceTimersByTimeAsync(10);
      expect(t.flash).toHaveBeenCalledWith(expect.stringContaining(c.expectMsg), "err");
      // In ended phase, escape calls back
      t.back.mockReset();
      t.view().act({ action: "escape", key: "Escape", desc: "", ctx: "ended" } as any, {} as KeyboardEvent);
      expect(t.back).toHaveBeenCalled();
      t.dispose();
    }

    // stepup_required -> accepted re-opens; cancelled ends
    h.requestStepUp.mockResolvedValueOnce(true);
    const t1 = setup("/ns/default/pods/web-0/shell?c=app", { armed: true });
    await vi.advanceTimersByTimeAsync(20);
    t1.cbs().onFrame({ id: "1", t: "err", code: 401, reason: "stepup_required", message: "step up" } as any);
    await vi.advanceTimersByTimeAsync(20);
    expect(t1.openStream).toHaveBeenCalledTimes(2);
    t1.dispose();

    h.requestStepUp.mockResolvedValueOnce(false);
    const t2 = setup("/ns/default/pods/web-0/shell?c=app", { armed: true });
    await vi.advanceTimersByTimeAsync(20);
    t2.cbs().onFrame({ id: "1", t: "err", code: 401, reason: "stepup_required", message: "step up" } as any);
    await vi.advanceTimersByTimeAsync(20);
    expect(t2.flash).toHaveBeenCalledWith("shell needs a recent two-factor verification (step-up cancelled)", "err");
    t2.dispose();
  });

  it("handles pod lookup failure, empty containers, picker cancel, and xterm load failure", async () => {
    // Pod lookup failure
    h.getObjectJson.mockRejectedValueOnce(new Error("not found"));
    const t1 = setup("/ns/default/pods/web-0/shell");
    await vi.advanceTimersByTimeAsync(10);
    expect(t1.flash).toHaveBeenCalledWith("not found", "err");
    t1.dispose();

    // Empty containers -> falls back to (default) in confirm dialog
    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [] } } });
    const t2 = setup("/ns/_/pods/web-0/shell");
    await vi.advanceTimersByTimeAsync(10);
    expect(textOf(t2.root)).toContain("(default)");
    t2.dispose();

    // Multiple containers -> picker cancel goes back
    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [{ name: "a" }, { name: "b" }] } } });
    const t3 = setup("/ns/default/pods/web-0/shell");
    await vi.advanceTimersByTimeAsync(10);
    expect(h.pickerProps.title).toBe("Containers(web-0)");
    expect(h.pickerProps.items).toHaveLength(2);
    h.pickerProps.onCancel();
    expect(t3.back).toHaveBeenCalled();
    t3.dispose();

    // Unmount before getObjectJson resolves
    let resPod!: (v: unknown) => void;
    h.getObjectJson.mockImplementationOnce(() => new Promise((r) => (resPod = r)));
    const t4 = setup("/ns/default/pods/web-0/shell");
    t4.dispose();
    resPod({ object: { spec: { containers: [{ name: "a" }] } } });
    await vi.advanceTimersByTimeAsync(10);

    // Frame after unmount is ignored
    const t5 = setup("/ns/default/pods/web-0/shell?c=app", { armed: true });
    await vi.advanceTimersByTimeAsync(20);
    const cbs = t5.cbs();
    t5.dispose();
    cbs.onFrame({ id: "1", t: "exit", code: 0 } as any);
    expect(t5.back).not.toHaveBeenCalled();

    // Confirm dialog cancel & confirm
    const t6 = setup("/ns/default/pods/web-0/shell?c=app");
    await vi.advanceTimersByTimeAsync(10);
    const cancel = findAll(t6.root, "button").find((b) => textOf(b).includes("Cancel"))!;
    cancel.props.onClick();
    expect(t6.back).toHaveBeenCalled();
    t6.dispose();

    const t7 = setup("/ns/default/pods/web-0/shell?c=app");
    await vi.advanceTimersByTimeAsync(10);
    findAll(t7.root, "form")[0]!.props.onSubmit({ preventDefault() {} });
    await vi.advanceTimersByTimeAsync(20);
    expect(t7.openStream).toHaveBeenCalled();
    t7.dispose();

    // Picker onPick arms shell and navigates
    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [{ name: "a" }, { name: "b" }] } } });
    const t8 = setup("/ns/default/pods/web-0/shell");
    await vi.advanceTimersByTimeAsync(10);
    h.pickerProps.onPick("b");
    expect(t8.env.router.route().container).toBe("b");
    t8.dispose();

    // Unmount during step-up ignores late resolution
    let resStepUp!: (ok: boolean) => void;
    h.requestStepUp.mockImplementationOnce(() => new Promise((r) => (resStepUp = r)));
    const t9 = setup("/ns/default/pods/web-0/shell?c=app", { armed: true });
    await vi.advanceTimersByTimeAsync(20);
    t9.cbs().onFrame({ id: "1", t: "err", code: 401, reason: "stepup_required", message: "step up" } as any);
    t9.dispose();
    resStepUp(true);
    await vi.advanceTimersByTimeAsync(10);

    // Unmount while begin() is awaiting xterm import
    const t10 = setup("/ns/default/pods/web-0/shell?c=app", { armed: true });
    t10.dispose();
    await vi.advanceTimersByTimeAsync(20);
    await Promise.resolve();
    await Promise.resolve();

    // Dynamic xterm import rejection ends the shell with an error flash
    h.xtermThrows = true;
    const t11 = setup("/ns/default/pods/web-0/shell?c=app", { armed: true });
    await vi.advanceTimersByTimeAsync(20);
    expect(t11.flash).toHaveBeenCalledWith("cannot load the terminal: xterm chunk failed", "err");
    expect(t11.back).toHaveBeenCalled();
    t11.dispose();
  });

  it("runs a debug session: shows debugStatus lines, switches title on debugReady, and shows cleanup on end screen", async () => {
    const debugFeatures = {
      enabled: true,
      node: true,
      images: [{ image: "busybox:1.36", description: "basic shell tools" }],
      profiles: ["general" as const],
    };
    const debugSpec: DebugLaunch = {
      op: "debug",
      mode: "ephemeral",
      ns: "default",
      pod: "web-0",
      image: "busybox:1.36",
      profile: "general",
      target: "app",
      command: ["sh"],
    };
    const t = setup("/ns/default/pods/web-0/debug", { debugFeatures, debugSpec });
    await vi.advanceTimersByTimeAsync(20);

    expect(t.openStream).toHaveBeenCalledWith(
      { ...debugSpec, cols: 80, rows: 24 },
      expect.any(Object),
    );
    expect(h.termMocks.options.disableStdin).toBe(true);
    expect(h.frameTitle?.name).toBe("debug web-0");
    expect(textOf(t.root)).toContain("Starting debug session…");

    // Progress lines appear before terminal attaches
    t.cbs().onFrame({ id: "1", t: "debugStatus", text: "pulling image busybox:1.36" });
    t.cbs().onFrame({ id: "1", t: "debugStatus", text: "starting" });
    expect(textOf(t.root)).toContain("pulling image busybox:1.36");
    expect(textOf(t.root)).toContain("starting");

    // debugReady transitions to running and sets title to debug <pod>/<container>
    t.cbs().onFrame({ id: "1", t: "debugReady", ns: "default", pod: "web-0", container: "debugger-ab12c" });
    expect(h.frameTitle?.name).toBe("debug web-0/debugger-ab12c");
    expect(h.termMocks.options.disableStdin).toBe(false);
    expect(h.termMocks.focus).toHaveBeenCalled();
    expect(textOf(t.root)).toContain("<<K9w-Debug>> Pod: default/web-0 | Container: debugger-ab12c");

    // Terminal I/O works identically to exec
    t.cbs().onData(new Uint8Array([111, 107]));
    expect(h.termMocks.write).toHaveBeenCalledWith(new Uint8Array([111, 107]));

    // Exit frame stays on end screen (does NOT auto-back) and shows ephemeral cleanup note
    t.cbs().onFrame({ id: "1", t: "exit", code: 0, cleanup: "ephemeral" });
    expect(t.back).not.toHaveBeenCalled();
    expect(textOf(t.root)).toContain("Debug session ended (exit 0).");
    expect(textOf(t.root)).toContain("The ephemeral container stays in the pod until the pod is replaced.");
    expect(t.view().ctxs).toEqual(["global", "ended"]);

    // What happened goes to the usual flash (bottom right), not a card over the terminal;
    // the frame title says how to go back.
    expect(t.flash).toHaveBeenCalledWith(
      "Debug session ended (exit 0). The ephemeral container stays in the pod until the pod is replaced.",
      "ok",
    );
    expect(findAll(t.root, "button").some((b) => textOf(b).includes("Back"))).toBe(false);
    expect(h.frameTitle?.hint).toBe("<esc>/<enter> back");
    t.dispose();
  });

  it("handles debug cleanup variants, refusal reasons, step-up retry, Ctrl-Shift-X ephemeral flash, and unarmed deep links", async () => {
    const debugFeatures = {
      enabled: true,
      node: true,
      images: [{ image: "busybox:1.36", description: "basic shell tools" }],
      profiles: ["general" as const],
    };

    // Unarmed deep link flashes and goes back without opening a stream
    const tUnarmed = setup("/ns/default/pods/web-0/debug", { debugFeatures });
    await vi.advanceTimersByTimeAsync(10);
    expect(tUnarmed.openStream).not.toHaveBeenCalled();
    expect(tUnarmed.back).toHaveBeenCalled();
    expect(tUnarmed.flash).toHaveBeenCalledWith(expect.stringContaining("Shift-d"), "warn");
    tUnarmed.dispose();

    // Copy pod exit cleanup variants: deleted, kept, failed
    for (const [cleanup, expectText] of [
      ["deleted", "Debug pod deleted."],
      ["kept", "Debug pod kept in the cluster until its TTL expires."],
      ["failed", "Failed to delete the debug pod; it will stop when its TTL expires."],
    ] as const) {
      const t = setup("/ns/default/pods/web-0/debug", {
        debugFeatures,
        debugSpec: { op: "debug", mode: "copy", ns: "default", pod: "web-0", image: "busybox:1.36", profile: "general" },
      });
      await vi.advanceTimersByTimeAsync(20);
      t.cbs().onFrame({ id: "1", t: "exit", code: 0, cleanup });
      expect(t.back).not.toHaveBeenCalled();
      expect(textOf(t.root)).toContain(expectText);
      t.dispose();
    }

    // Refusal error stays on end screen with reason text and cleanup
    const tErr = setup("/ns/_/nodes/node-1/debug", {
      debugFeatures,
      debugSpec: { op: "debug", mode: "node", node: "node-1", image: "busybox:1.36", profile: "general" },
    });
    await vi.advanceTimersByTimeAsync(20);
    expect(h.frameTitle?.name).toBe("debug node/node-1");
    tErr.cbs().onFrame({ id: "1", t: "err", code: 403, reason: "pull_failed", message: "ImagePullBackOff", cleanup: "deleted" });
    expect(tErr.back).not.toHaveBeenCalled();
    expect(textOf(tErr.root)).toContain("failed to pull debug image: ImagePullBackOff");
    expect(textOf(tErr.root)).toContain("Debug pod deleted.");
    tErr.dispose();

    // stepup_required -> accepted re-opens stream
    h.requestStepUp.mockResolvedValueOnce(true);
    const tStep = setup("/ns/default/pods/web-0/debug", {
      debugFeatures,
      debugSpec: { op: "debug", mode: "ephemeral", ns: "default", pod: "web-0", image: "busybox:1.36", profile: "general" },
    });
    await vi.advanceTimersByTimeAsync(20);
    tStep.cbs().onFrame({ id: "1", t: "err", code: 401, reason: "stepup_required", message: "verify" });
    await vi.advanceTimersByTimeAsync(20);
    expect(tStep.openStream).toHaveBeenCalledTimes(2);
    // Ctrl-Shift-X (leave) flashes ephemeral persistence note and goes back
    tStep.view().act({ action: "leave", key: "", desc: "", ctx: "shell" } as any, {} as KeyboardEvent);
    expect(tStep.flash).toHaveBeenCalledWith(expect.stringContaining("stays in the pod until the pod is replaced"), "info");
    expect(tStep.back).toHaveBeenCalledTimes(1);
    tStep.dispose();
  });

  it("animates spinner and elapsed seconds on the active debug status line, marks earlier lines with ✓, respects prefers-reduced-motion, and stops timers on ready/error", async () => {
    const debugFeatures = {
      enabled: true,
      node: true,
      images: [{ image: "nicolaka/netshoot:v0.13", description: "network troubleshooting" }],
      profiles: ["general" as const],
    };
    const debugSpec: DebugLaunch = {
      op: "debug",
      mode: "ephemeral",
      ns: "default",
      pod: "web-0",
      image: "nicolaka/netshoot:v0.13",
      profile: "general",
      command: ["sh"],
    };

    // Normal motion: spinner animates, elapsed ticks, earlier lines get ✓, hint is shown
    const t = setup("/ns/default/pods/web-0/debug", { debugFeatures, debugSpec });
    await vi.advanceTimersByTimeAsync(20);
    expect(textOf(t.root)).toContain("Press Esc or Ctrl+C to cancel.");

    t.cbs().onFrame({ id: "1", t: "debugStatus", text: "adding ephemeral container" });
    t.cbs().onFrame({ id: "1", t: "debugStatus", text: "pulling image nicolaka/netshoot:v0.13" });

    const lines = () => findAll(t.root, "div").filter((d) => d.props.class === "debug-status-line");
    expect(lines()).toHaveLength(2);
    // Earlier line gets ✓ and no spinner/elapsed
    expect(textOf(lines()[0]!)).toContain("✓");
    expect(textOf(lines()[0]!)).toContain("adding ephemeral container");
    // Last line has spinner + elapsed seconds
    const spinEl = () => findAll(t.root, "span").find((s) => "data-debug-spin" in s.props);
    const elapsedEl = () => findAll(t.root, "span").find((s) => "data-debug-elapsed" in s.props);
    const firstGlyph = textOf(spinEl()!);
    expect(firstGlyph).toBe("⠋");
    expect(textOf(elapsedEl()!)).toBe("0s");

    await vi.advanceTimersByTimeAsync(80);
    expect(textOf(spinEl()!)).not.toBe(firstGlyph);
    await vi.advanceTimersByTimeAsync(2000);
    expect(textOf(elapsedEl()!)).toBe("2s");

    // debugReady unmounts status panel and stops all timers
    t.cbs().onFrame({ id: "1", t: "debugReady", ns: "default", pod: "web-0", container: "debugger-ab12c" });
    expect(findAll(t.root, "div").some((d) => "data-debug-status" in d.props)).toBe(false);
    expect(vi.getTimerCount()).toBe(0);
    t.dispose();

    // Error also stops all timers
    const tErr = setup("/ns/default/pods/web-0/debug", { debugFeatures, debugSpec });
    await vi.advanceTimersByTimeAsync(20);
    expect(vi.getTimerCount()).toBeGreaterThan(0);
    tErr.cbs().onFrame({ id: "1", t: "err", code: 502, reason: "pull_failed", message: "ImagePullBackOff" });
    expect(findAll(tErr.root, "div").some((d) => "data-debug-status" in d.props)).toBe(false);
    expect(vi.getTimerCount()).toBe(0);
    tErr.dispose();

    // prefers-reduced-motion: reduce shows static "…" and schedules no spinner interval
    vi.stubGlobal("matchMedia", () => ({ matches: true }));
    const tRed = setup("/ns/default/pods/web-0/debug", { debugFeatures, debugSpec });
    await vi.advanceTimersByTimeAsync(20);
    tRed.cbs().onFrame({ id: "1", t: "debugStatus", text: "pulling image nicolaka/netshoot:v0.13" });
    const redSpin = findAll(tRed.root, "span").find((s) => "data-debug-spin" in s.props)!;
    expect(textOf(redSpin)).toBe("…");
    await vi.advanceTimersByTimeAsync(160);
    expect(textOf(redSpin)).toBe("…");
    // Only the 1s elapsed timer is running, not the 80ms spinner timer
    expect(vi.getTimerCount()).toBe(1);
    tRed.dispose();
    expect(vi.getTimerCount()).toBe(0);
  });

  it("shows the node debug tip explaining why node tools are missing once debugReady arrives for node mode only", async () => {
    const debugFeatures = {
      enabled: true,
      node: true,
      images: [{ image: "busybox:1.36", description: "basic shell tools" }],
      profiles: ["general" as const],
    };
    const tNode = setup("/ns/_/nodes/node-1/debug", {
      debugFeatures,
      debugSpec: { op: "debug", mode: "node", node: "node-1", image: "busybox:1.36", profile: "general" },
    });
    await vi.advanceTimersByTimeAsync(20);
    expect(findAll(tNode.root, "div").some((d) => d.props["data-shell-tip"] === "node")).toBe(false);

    tNode.cbs().onFrame({ id: "1", t: "debugReady", ns: "default", pod: "k9w-debug-node", container: "debugger" });
    const tip = findAll(tNode.root, "div").find((d) => d.props["data-shell-tip"] === "node")!;
    expect(tip).toBeDefined();
    expect(textOf(tip).replace(/\s+/g, " ").trim()).toBe(
      "This shell runs in the debug image, not on the node: the node's filesystem is at /host. Run chroot /host to use the node's own tools (systemctl, journalctl, crictl). If the node's shell setup prints errors at each prompt (such as grep: tty: No such file or directory), use chroot /host bash --norc: it skips the node's bashrc. On a control-plane node, kubectl needs the admin kubeconfig: kubectl --kubeconfig /etc/kubernetes/admin.conf get nodes. exit leaves the chroot.",
    );
    tNode.dispose();

    const tPod = setup("/ns/default/pods/web-0/debug", {
      debugFeatures,
      debugSpec: { op: "debug", mode: "ephemeral", ns: "default", pod: "web-0", image: "busybox:1.36", profile: "general" },
    });
    await vi.advanceTimersByTimeAsync(20);
    tPod.cbs().onFrame({ id: "1", t: "debugReady", ns: "default", pod: "web-0", container: "debugger-ab12c" });
    expect(findAll(tPod.root, "div").some((d) => d.props["data-shell-tip"] === "node")).toBe(false);
    tPod.dispose();
  });
});
