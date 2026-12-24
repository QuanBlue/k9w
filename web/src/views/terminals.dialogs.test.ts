// The terminal area's dialogs, keys and tab bar (TerminalsView alone: TermPane and the dialogs are stubs).
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRouter } from "../router";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { createTerminalManager, setTerminalsForTest, type TerminalManager, type TermTarget } from "../term/sessions";
import type { StreamHandlers } from "../ws/client";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { TerminalsView } from "./TerminalsView";

const h = vi.hoisted(() => ({
  frame: undefined as any,
  panes: [] as any[],
  picker: undefined as any,
  containers: undefined as any,
  debug: undefined as any,
  lazy: undefined as any,
  upload: undefined as any,
  download: undefined as any,
  confirm: undefined as any,
  theme: undefined as any,
  listClusters: vi.fn(),
  getObjectJson: vi.fn(),
  getMe: vi.fn(),
  add: vi.fn(),
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  listClusters: (...a: unknown[]) => h.listClusters(...a),
  getObjectJson: (...a: unknown[]) => h.getObjectJson(...a),
  getMe: (...a: unknown[]) => h.getMe(...a),
  featuresFor: (c: string) => (c === "lab" ? { exec: false, debug: { enabled: false, node: false, images: [], profiles: [] } } : undefined),
}));
vi.mock("../theme", async () => {
  const { createSignal } = await import("solid-js");
  const [theme, set] = createSignal("dark");
  h.theme = set;
  return { activeTheme: theme };
});
vi.mock("../components/Frame", () => ({
  Frame: (p: { title: unknown; children: unknown }) => ((h.frame = p), p.children),
  Banner: (p: { children: unknown }) => p.children,
}));
vi.mock("../components/Dialogs", () => ({ ConfirmDialog: (p: any) => ((h.confirm = p), null) }));
vi.mock("../components/Picker", () => ({ Picker: (p: any) => ((h.containers = p), null) }));
vi.mock("../components/Splitter", () => ({ Splitter: () => null }));
vi.mock("../components/Lazy", () => ({
  lazyDialog: (load: unknown, what: string, onFail: unknown) => ((h.lazy = { load, what, onFail }), (p: any) => ((h.debug = p), null)),
}));
vi.mock("./DebugDialog", () => ({ default: "debug dialog chunk" }));
vi.mock("./TermPicker", () => ({ TermPicker: (p: any) => ((h.picker = p), null) }));
vi.mock("./TermPane", () => ({ TermPane: (p: any) => (h.panes.push(p), null) }));
vi.mock("../term/uploads", async (orig) => ({ ...(await orig<typeof import("../term/uploads")>()), uploadsFor: () => ({ add: h.add }) }));
vi.mock("./TermFileDialogs", () => ({ UploadDialog: (p: any) => ((h.upload = p), null), DownloadDialog: (p: any) => ((h.download = p), null) }));

const allow = { exec: true, debug: { enabled: true, node: true, images: [], profiles: ["general"] } };
let keys: ((e: KeyboardEvent) => void)[] = [];
let modal = false;
let active: any = null;
let xterm: { blur: ReturnType<typeof vi.fn>; closest: (s: string) => unknown };

function setup(o: { max?: number; me?: Record<string, unknown> } = {}) {
  const streams: { h: StreamHandlers }[] = [];
  const focus: number[] = [];
  const retheme = vi.fn();
  const m: TerminalManager = createTerminalManager({
    client: () => ({
      openStream: (_open: unknown, hd: StreamHandlers) => {
        streams.push({ h: hd });
        return { id: String(streams.length), sendData: vi.fn(), resize: vi.fn(), close: vi.fn() };
      },
      start() {},
      stop() {},
      sessionReplaced() {},
    }),
    loadXterm: async () => ({
      createTerm: () =>
        ({
          term: { cols: 80, rows: 24, options: {}, focus: () => focus.push(1), blur() {}, write() {}, attachCustomKeyEventHandler() {}, onData() {}, onBinary() {}, onResize() {} },
          fit() {},
          write() {},
          handleKey: () => true,
          dispose() {},
          retheme,
        }) as any,
    }),
    makeHost: () => null,
    park() {},
    stepUp: () => new Promise<boolean>(() => {}),
    storage: () => ({ getItem: () => null, setItem() {}, removeItem() {} }),
    base: "",
  });
  const flash = vi.fn();
  m.configure({ username: "alice", maxSessions: o.max ?? 8, fileMaxBytes: 4096, flash });
  setTerminalsForTest(m);
  const router = createRouter({ state: null, pushState() {}, replaceState() {}, back() {}, go() {} }, "/ns/_/k9w-terminals", "");
  const back = vi.fn();
  let view: ViewHandle | null = null;
  const env = {
    router,
    me: o.me ?? { clusterId: "default", cluster: "prod", features: allow },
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
          return createComponent(TerminalsView as any, {});
        },
      }) as any,
    root,
  );
  return { m, streams, focus, retheme, flash, back, root, dispose, view: () => view! };
}

const tick = () => vi.advanceTimersByTimeAsync(10);
const ev = (o: Record<string, unknown> = {}) => ({ key: "", code: "", altKey: false, ctrlKey: false, metaKey: false, shiftKey: false, type: "keydown", defaultPrevented: false, isComposing: false, preventDefault: vi.fn(), stopPropagation: vi.fn(), ...o }) as any;
const press = (o: Record<string, unknown>) => {
  const e = ev(o);
  for (const l of [...keys]) l(e);
  return e;
};
const tabs = (root: Node) => findAll(root, "div").filter((d) => d.props["data-term-tab"] !== undefined);
const button = (root: Node, attr: string) => findAll(root, "button").find((b) => b.props[attr] !== undefined)!;
const shell = (pod: string, cluster = "default"): TermTarget => ({ cluster, mode: "shell", ns: "team", pod, container: "app" });
const debug = (mode: "ephemeral" | "copy" | "node"): TermTarget => ({ cluster: "default", mode, image: "busybox", profile: "general", ...(mode === "node" ? { node: "n1" } : { ns: "team", pod: "web-0" }) });
const text = (make: () => unknown) => {
  const root = createNode("m");
  const dispose = render(() => make() as any, root);
  const s = textOf(root);
  dispose();
  return s;
};
/** Opens terminals and lets their shells go live. */
async function live(t: ReturnType<typeof setup>, ...targets: TermTarget[]) {
  const out = targets.map((x) => t.m.open(x)!);
  await tick();
  for (const s of t.streams) s.h.onData!(new Uint8Array([1]));
  await tick();
  return out;
}
const pick = async (c: Record<string, unknown>, mode = "shell") => {
  press({ key: "t", code: "KeyT", altKey: true });
  h.picker.onPick(c, mode);
  await tick();
};
const pod = { kind: "pod", ns: "team", name: "web-0", cluster: "default" };

beforeEach(() => {
  vi.useFakeTimers();
  keys = [];
  modal = false;
  h.panes = [];
  h.picker = h.containers = h.debug = h.upload = h.download = h.confirm = undefined;
  for (const f of [h.listClusters, h.getObjectJson, h.getMe, h.add]) f.mockReset();
  h.listClusters.mockResolvedValue({ clusters: [{ id: "default", displayName: "prod", label: "PRD", color: "red" }] });
  xterm = { blur: vi.fn(), closest: (s) => (s === ".xterm" ? {} : null) };
  active = null;
  vi.stubGlobal("document", {
    get activeElement() {
      return active;
    },
    querySelector: () => (modal ? {} : null),
    addEventListener: (_t: string, fn: (e: KeyboardEvent) => void) => keys.push(fn),
    removeEventListener: (_t: string, fn: (e: KeyboardEvent) => void) => (keys = keys.filter((x) => x !== fn)),
  });
});
afterEach(() => {
  setTerminalsForTest(undefined);
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("terminal area: clusters, theme and focus", () => {
  it("falls back to the session's own cluster when the list cannot be read", async () => {
    for (const [me, id, name] of [
      [{ clusterId: "main", cluster: "Main", features: allow }, "main", "Main"],
      [{ features: allow }, "default", "default"],
    ] as const) {
      h.listClusters.mockRejectedValueOnce(new Error("down"));
      const t = setup({ me });
      await tick();
      press({ key: "t", code: "KeyT", altKey: true });
      expect(h.picker.source).toBeUndefined();
      expect(h.picker.clusters).toEqual([expect.objectContaining({ id, displayName: name, primary: true })]);
      t.dispose();
    }
  });

  it("repaints on a theme switch and takes focus off a dead terminal", async () => {
    const t = setup();
    const [s] = await live(t, shell("a"));
    h.theme("light");
    expect(t.retheme).toHaveBeenCalled();
    active = xterm;
    s!.setState("ended");
    expect(xterm.blur).toHaveBeenCalled();
    h.theme("dark");
    t.dispose();
  });

  it("describes the ended tab and closes it without asking", async () => {
    const t = setup();
    const [s] = await live(t, shell("a"));
    expect(h.frame.title.hint).toBe("<:> command  <esc> back to the terminal");
    // The keyboard goes into the terminal (the fake document runs every listener).
    active = xterm;
    press({ type: "focusin" });
    await tick();
    expect(h.frame.title.hint).toBe("<esc> leave input  <ctrl-shift-x> back");
    active = null;
    s!.setState("ended");
    expect(h.frame.title.hint).toBe("<esc>/<enter> back");
    expect(t.view().ctxs).toContain("ended");
    expect(tabs(t.root)[0]!.props.title).toContain("ended: its output stays readable");
    expect(textOf(tabs(t.root)[0]!)).toContain("ended");
    press({ key: "w", code: "KeyW", altKey: true });
    expect(h.confirm).toBeUndefined();
    expect(t.m.tabs()).toEqual([]);
    expect(h.frame.title.hint).toBeUndefined();
    press({ key: "w", code: "KeyW", altKey: true });
    t.dispose();
  });
});

describe("terminal area: picking what to open", () => {
  it("says so when the cluster's features cannot be read, or forbid it", async () => {
    const t = setup();
    h.getMe.mockRejectedValueOnce(new Error("unreachable"));
    await pick({ ...pod, cluster: "other" });
    expect(t.flash).toHaveBeenLastCalledWith("cannot read what cluster other allows: unreachable", "err");
    await pick({ ...pod, cluster: "lab" });
    expect(t.flash).toHaveBeenLastCalledWith("shell is disabled on this server (features.exec is false)", "err");
    await pick({ ...pod, cluster: "lab" }, "debug-pod");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("debug containers need the shell feature"), "err");
    await pick({ kind: "node", ns: "", name: "n1", cluster: "lab" }, "debug-pod");
    expect(t.flash).toHaveBeenLastCalledWith(expect.stringContaining("node debug needs the shell feature"), "err");
    expect(t.m.tabs()).toEqual([]);
    t.dispose();
  });

  it("asks the debug dialog for the image of a pod or node, then opens that session", async () => {
    const t = setup();
    h.getMe.mockResolvedValue({ features: allow });
    await pick({ ...pod, cluster: "other" }, "debug-pod");
    expect(h.getMe).toHaveBeenCalledWith({ cluster: "other", background: true });
    expect(h.debug.target).toEqual({ kind: "pod", ns: "team", name: "web-0" });
    expect(h.debug.cluster).toBe("other");
    expect(h.debug.features).toEqual(allow.debug);
    h.debug.onClose();
    await tick();
    await pick({ kind: "node", ns: "", name: "n1", cluster: "default" }, "debug-node");
    expect(h.debug.target).toEqual({ kind: "node", name: "n1" });
    h.debug.onStart({ mode: "node", node: "n1", image: "busybox", profile: "general" });
    await tick();
    expect(t.m.tabs()[0]!.target).toMatchObject({ cluster: "default", mode: "node", node: "n1" });
    t.dispose();
  });

  it("loads the debug dialog's chunk and closes if it cannot", async () => {
    expect(h.lazy.what).toBe("the debug dialog");
    expect(await h.lazy.load()).toMatchObject({ default: "debug dialog chunk" });
    const onClose = vi.fn();
    h.lazy.onFail({ onClose });
    expect(onClose).toHaveBeenCalled();
  });

  it("opens a named container at once, and lists several (without init ones)", async () => {
    const t = setup();
    await pick({ ...pod, container: "side" });
    expect(t.m.tabs()[0]!.target).toMatchObject({ container: "side" });
    expect(h.getObjectJson).not.toHaveBeenCalled();

    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { initContainers: [{ name: "init" }], containers: [{ name: "a" }], ephemeralContainers: [{ name: "dbg" }] } } });
    await pick(pod);
    expect(h.containers.title).toBe("Containers(web-0)");
    expect(h.containers.items).toEqual([
      { value: "a", label: "a", note: undefined },
      { value: "dbg", label: "dbg", note: "(ephemeral)" },
    ]);
    h.containers.onCancel();
    await tick();
    expect(t.m.tabs()).toHaveLength(1);
    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [{ name: "a" }, { name: "b" }] } } });
    await pick(pod);
    h.containers.onPick("b");
    await tick();
    expect(t.m.tabs()[1]!.target).toEqual({ cluster: "default", mode: "shell", ns: "team", pod: "web-0", container: "b" });
    t.dispose();
  });

  it("uses the session's features for the default cluster when it has no id", async () => {
    const t = setup({ me: { features: allow } });
    await pick({ ...pod, container: "app" });
    expect(h.getMe).not.toHaveBeenCalled();
    expect(t.m.tabs()).toHaveLength(1);
    t.dispose();
  });

  it("opens the default container of a pod that lists none, and reports a pod it cannot read", async () => {
    const t = setup();
    h.getObjectJson.mockResolvedValueOnce({ object: {} });
    await pick(pod);
    expect(t.m.tabs()[0]!.target).toMatchObject({ container: "" });
    h.getObjectJson.mockRejectedValueOnce(new Error("gone"));
    await pick(pod);
    expect(t.flash).toHaveBeenLastCalledWith("gone", "err");
    t.dispose();
  });

  it("opens nothing once the area was left while it was reading", async () => {
    const a = setup();
    press({ key: "t", code: "KeyT", altKey: true });
    h.picker.onPick(pod, "shell");
    a.dispose();
    await tick();
    expect(h.getObjectJson).not.toHaveBeenCalled();

    const b = setup();
    let answer!: (v: unknown) => void;
    h.getObjectJson.mockReturnValue(new Promise((r) => (answer = r)));
    await pick(pod);
    b.dispose();
    answer({ object: {} });
    await tick();
    expect(b.m.tabs()).toEqual([]);
  });
});

describe("terminal area: keys", () => {
  it("leaves handled, composing and in-dialog keys alone", async () => {
    const t = setup();
    await live(t, shell("a"), shell("b"));
    const chord = { key: "1", code: "Digit1", altKey: true };
    for (const extra of [{ defaultPrevented: true }, { isComposing: true }]) expect(press({ ...chord, ...extra }).preventDefault).not.toHaveBeenCalled();
    modal = true;
    expect(press(chord).preventDefault).not.toHaveBeenCalled();
    modal = false;
    // The keyup of a chord is swallowed without acting twice.
    const before = t.m.active();
    expect(press({ ...chord, type: "keyup" }).preventDefault).toHaveBeenCalled();
    expect(t.m.active()).toBe(before);
    // Plain Escape goes to a running shell.
    expect(press({ key: "Escape" }).preventDefault).not.toHaveBeenCalled();
    t.dispose();
  });

  it("cancels a starting debug session with Esc or Ctrl-C only", async () => {
    const t = setup();
    expect(press({ key: "Escape" }).preventDefault).not.toHaveBeenCalled();
    for (const k of [{ key: "Escape" }, { key: "C", ctrlKey: true }]) {
      t.m.open(debug("copy"));
      await tick();
      expect(h.frame.title.hint).toBe("<esc>/<ctrl-c> cancel");
      for (const other of [{ key: "a" }, { key: "Escape", shiftKey: true }, { key: "c", ctrlKey: true, shiftKey: true }]) expect(press(other).preventDefault).not.toHaveBeenCalled();
      expect(press(k).preventDefault).toHaveBeenCalled();
      expect(t.m.tabs()).toEqual([]);
      expect(t.flash).toHaveBeenLastCalledWith("debug session cancelled", "info");
    }
    t.dispose();
  });

  it("acts on the hint bar and help: leave, tab actions, Esc back to the terminal", async () => {
    const t = setup();
    const binding = (action: string, k = "x") => ({ action, keys: [k] }) as any;
    t.view().act(binding("escape"), ev());
    expect(t.back).toHaveBeenCalledTimes(1);
    const [a, b] = await live(t, shell("a"), shell("b"));
    t.view().act(binding("leave"), ev());
    expect(t.back).toHaveBeenCalledTimes(2);
    t.view().act(binding("termTab", "A-1"), ev());
    expect(t.m.active()).toBe(a);
    t.view().act(binding("termStep", "A-ArrowRight"), ev());
    expect(t.m.active()).toBe(b);
    t.view().act(binding("help"), ev());
    const before = t.focus.length;
    t.view().act(binding("escape"), ev());
    expect(t.focus.length).toBe(before + 1);
    active = xterm;
    t.view().act(binding("escape"), ev());
    expect(t.back).toHaveBeenCalledTimes(3);
    t.dispose();
  });
});

describe("terminal area: tabs and panes", () => {
  it("selects, closes and splits from the tab bar, marking the other pane's tab", async () => {
    const t = setup();
    const [a, b] = await live(t, shell("a"), shell("b", "other"));
    const [ta, tb] = tabs(t.root);
    expect(ta!.props.title).toBe("1: a/app on prod: live");
    expect(tb!.props.title).toBe("2: b/app on other: live");
    expect(textOf(ta!)).toContain("PRD");
    const down = ev();
    ta!.props.onMouseDown(down);
    expect(down.preventDefault).toHaveBeenCalled();
    ta!.props.onClick();
    expect(t.m.active()).toBe(a);

    for (const x of findAll(t.root, "button")) {
      const e = ev();
      x.props.onMouseDown?.(e);
      expect(e.preventDefault).toHaveBeenCalled();
    }
    button(t.root, "data-term-split-btn").props.onClick();
    expect(t.m.split()).toBe(true);
    expect(tabs(t.root)[1]!.props.class).toContain("term-tab-other");

    const e = ev();
    findAll(tabs(t.root)[1]!, "button")[0]!.props.onClick(e);
    expect(e.stopPropagation).toHaveBeenCalled();
    expect(h.confirm.title).toBe("Close terminal");
    h.confirm.onCancel();
    await tick();
    expect(t.m.tabs()).toHaveLength(2);
    expect(t.m.tabs()).toContain(b);
    t.dispose();
  });

  it("focuses a pane by clicking it, and hints at an empty one", async () => {
    const t = setup();
    await live(t, shell("a"));
    press({ key: "\\", code: "Backslash", altKey: true });
    const wraps = () => findAll(t.root, "div").filter((d) => d.props["data-term-pane-slot"] !== undefined);
    expect(textOf(wraps()[1]!)).toContain("Click a tab to show it here");
    wraps()[1]!.props.onMouseDown();
    expect(t.m.focusPane()).toBe(1);
    wraps()[1]!.props.onMouseDown();
    expect(t.m.focusPane()).toBe(1);
    h.panes[0].onFocus();
    expect(t.m.focusPane()).toBe(0);
    expect(h.panes[0].focused).toBe(true);
    t.dispose();
  });

  it("spins the mark of a terminal that waits, and stops when none does", async () => {
    const t = setup();
    const s = t.m.open(debug("node"))!;
    await tick();
    const mark = () => textOf(findAll(tabs(t.root)[0]!, "span").find((x) => String(x.props.class) === "term-tab-state")!);
    const first = mark();
    await vi.advanceTimersByTimeAsync(200);
    expect(mark()).not.toBe(first);
    s.setState("stepup");
    expect(tabs(t.root)[0]!.props.title).toContain("waiting for a two-factor verification");
    s.setState("live");
    expect(mark()).toBe("●");
    t.dispose();
  });

  it("says what closing each kind of running session does", async () => {
    const t = setup();
    for (const [mode, says] of [
      ["ephemeral", "the ephemeral container stays in the pod"],
      ["copy", "deletes its debug pod"],
      ["node", "deletes its debug pod"],
    ] as const) {
      const s = t.m.open(debug(mode))!;
      await tick();
      press({ key: "w", code: "KeyW", altKey: true });
      expect(text(() => h.confirm.message)).toContain(says);
      h.confirm.onConfirm();
      expect(t.m.byId(s.id)).toBeUndefined();
      await tick();
    }
    await live(t, shell("a"));
    press({ key: "w", code: "KeyW", altKey: true });
    expect(text(() => h.confirm.message)).toContain("on cluster default is running. Closing the tab ends the shell.");
    t.dispose();
  });
});

describe("terminal area: files", () => {
  it("offers files only for a live terminal the server named", async () => {
    const t = setup();
    const up = () => button(t.root, "data-term-upload-btn");
    const down = () => button(t.root, "data-term-download-btn");
    expect(up().props.title).toBe("no terminal");
    up().props.onClick();
    down().props.onClick();
    const s = t.m.open(shell("a"))!;
    await tick();
    expect(up().props.title).toBe("the terminal is not running");
    t.streams[0]!.h.onData!(new Uint8Array([1]));
    expect(down().props.title).toContain("file transfer is not ready");
    expect(h.upload).toBeUndefined();
    expect(h.download).toBeUndefined();
    s.setFileToken("tok");
    expect(up().props.disabled).toBe(false);
    expect(down().props.title).toBe("Download a file of the container");
    t.dispose();
  });

  it("toggles the popovers and reports their results", async () => {
    const t = setup();
    const [s] = await live(t, shell("a"));
    s!.setFileToken("tok");
    const up = button(t.root, "data-term-upload-btn");
    const down = button(t.root, "data-term-download-btn");
    up.props.onClick();
    expect(h.upload).toMatchObject({ label: "a/app", target: { token: "tok", cluster: "default" }, maxBytes: 4096, isNode: false });
    expect(up.props["aria-expanded"]).toBe(true);
    h.upload.onDone("sent", "ok");
    expect(t.flash).toHaveBeenLastCalledWith("a/app: sent", "ok");
    expect(up.props["aria-expanded"]).toBe(true);
    up.props.onClick();
    expect(up.props["aria-expanded"]).toBe(false);

    down.props.onClick();
    expect(down.props["aria-expanded"]).toBe(true);
    down.props.onClick();
    expect(down.props["aria-expanded"]).toBe(false);
    down.props.onClick();
    h.download.onDone("saved", "ok");
    await tick();
    expect(t.flash).toHaveBeenLastCalledWith("a/app: saved", "ok");
    expect(down.props["aria-expanded"]).toBe(false);
    up.props.onClick();
    h.upload.onClose();
    await tick();
    expect(up.props["aria-expanded"]).toBe(false);
    down.props.onClick();
    expect(h.download).toMatchObject({ label: "a/app", maxBytes: 4096, isNode: false });
    h.download.onClose();
    await tick();
    expect(down.props["aria-expanded"]).toBe(false);
    expect(up.props["aria-expanded"]).toBe(false);
    t.dispose();
  });

  it("uploads files dropped on a pane, or says why it cannot", async () => {
    const t = setup();
    const [a, b] = await live(t, shell("a"), shell("b"));
    t.m.select(a!.id);
    const files = [{ file: { name: "f" } }];
    const pane = () => h.panes.at(-1);
    pane().onDropFiles(files);
    expect(t.flash).toHaveBeenLastCalledWith("cannot upload to a/app: file transfer is not ready for this terminal (the server did not name its session)", "warn");
    a!.setFileToken("ta");
    b!.setFileToken("tb");
    pane().onDropFiles(files);
    expect(h.add).toHaveBeenCalledWith(files, 4096);
    expect(h.upload.target.token).toBe("ta");
    const open = h.upload;
    pane().onDropFiles(files);
    expect(h.upload).toBe(open);
    t.m.select(b!.id);
    pane().onDropFiles(files);
    expect(h.upload.target.token).toBe("tb");
    // A pane whose own terminal stopped, beside a running one.
    const gone = pane();
    b!.setState("stepup");
    t.m.select(a!.id);
    gone.onDropFiles(files);
    expect(t.flash).toHaveBeenLastCalledWith("cannot upload to b/app: file transfer is not ready", "warn");
    t.dispose();
  });
});

describe("terminal area: a tab that is already gone", () => {
  it("asks nothing when its close button is used again", async () => {
    const t = setup();
    const [a] = await live(t, shell("a"), shell("b"));
    const close = findAll(tabs(t.root)[0]!, "button")[0]!.props.onClick;
    t.m.close(a!.id);
    await tick();
    close(ev());
    expect(h.confirm).toBeUndefined();
    expect(t.m.tabs()).toHaveLength(1);
    t.dispose();
  });
});
