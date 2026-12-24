// The terminal area (TerminalsView, TermPane) over a manager with fake sockets and terminals.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRouter } from "../router";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { createTerminalManager, setTerminalsForTest, type TerminalManager, type TermTarget } from "../term/sessions";
import type { StreamHandlers } from "../ws/client";
import { EnvCtx, type Env, type ViewHandle } from "./env";
import { TerminalsView } from "./TerminalsView";

const h = vi.hoisted(() => ({
  frame: undefined as any,
  picker: undefined as any,
  upload: undefined as any,
  download: undefined as any,
  confirm: undefined as any,
  getObjectJson: vi.fn(),
  add: vi.fn(),
}));

vi.mock("../api", async (orig) => ({
  ...(await orig<typeof import("../api")>()),
  listClusters: async () => ({
    clusters: [
      { id: "default", displayName: "main", server: "", primary: true, status: "ok", color: "red", label: "prod" },
      { id: "lab", displayName: "lab", server: "", primary: false, status: "ok" },
    ],
  }),
  getObjectJson: (...a: unknown[]) => h.getObjectJson(...a),
  featuresFor: (c: string) => (c === "lab" ? { exec: true, debug: { enabled: true, node: true, images: [], profiles: ["general"] } } : undefined),
}));
vi.mock("../theme", () => ({ activeTheme: () => "dark" }));
vi.mock("../components/Frame", () => ({
  Frame: (p: { title: unknown; children: unknown }) => ((h.frame = p), p.children),
  Banner: (p: { children: unknown }) => p.children,
}));
vi.mock("../components/Dialogs", () => ({ ConfirmDialog: (p: any) => ((h.confirm = p), null) }));
vi.mock("../components/Splitter", () => ({ Splitter: () => null }));
vi.mock("./TermPicker", () => ({ TermPicker: (p: any) => ((h.picker = p), null) }));
vi.mock("../term/uploads", async (orig) => ({ ...(await orig<typeof import("../term/uploads")>()), uploadsFor: () => ({ add: h.add }) }));
vi.mock("./TermFileDialogs", () => ({ UploadDialog: (p: any) => ((h.upload = p), null), DownloadDialog: (p: any) => ((h.download = p), null) }));

type Stream = { cluster: string; open: any; h: StreamHandlers; handle: { close: ReturnType<typeof vi.fn> } };

let keyListeners: ((e: KeyboardEvent) => void)[] = [];

function setup(o: { max?: number; store?: Map<string, string> } = {}) {
  const streams: Stream[] = [];
  const store = o.store ?? new Map<string, string>();
  const m: TerminalManager = createTerminalManager({
    client: (cluster) => ({
      openStream: (open: any, hd: StreamHandlers) => {
        const handle = { id: String(streams.length + 1), sendData: vi.fn(), resize: vi.fn(), close: vi.fn() };
        streams.push({ cluster, open, h: hd, handle });
        return handle;
      },
      start() {},
      stop() {},
      sessionReplaced() {},
    }),
    loadXterm: async () => ({
      createTerm: () =>
        ({
          term: { cols: 80, rows: 24, options: {}, focus: vi.fn(), blur() {}, write() {}, attachCustomKeyEventHandler() {}, onData() {}, onBinary() {}, onResize() {} },
          fit() {},
          write() {},
          handleKey: () => true,
          dispose() {},
          retheme() {},
        }) as any,
    }),
    makeHost: () => null,
    park() {},
    stepUp: async () => false,
    storage: () => ({ getItem: (k) => store.get(k) ?? null, setItem: (k, v) => void store.set(k, v), removeItem: (k) => void store.delete(k) }),
    base: "",
  });
  const flash = vi.fn();
  m.configure({ username: "alice", maxSessions: o.max ?? 8, fileMaxBytes: 4096, flash });
  setTerminalsForTest(m);
  const history = { state: null, pushState() {}, replaceState() {}, back() {}, go() {} };
  const router = createRouter(history, "/ns/_/k9w-terminals", "");
  const back = vi.fn();
  let view: ViewHandle | null = null;
  const env = {
    router,
    me: { clusterId: "default", features: { exec: true, debug: { enabled: true, node: true, images: [], profiles: ["general"] } } },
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
  return { m, streams, flash, back, root, dispose, view: () => view!, store };
}

const tick = () => vi.advanceTimersByTimeAsync(10);
const press = (key: string, code: string, extra: Partial<KeyboardEvent> = {}) => {
  const e = { key, code, altKey: true, ctrlKey: false, metaKey: false, shiftKey: false, type: "keydown", defaultPrevented: false, isComposing: false, preventDefault: vi.fn(), stopPropagation: vi.fn(), ...extra } as unknown as KeyboardEvent;
  for (const l of [...keyListeners]) l(e);
  return e;
};
const tabs = (root: Node) => findAll(root, "div").filter((d) => d.props["data-term-tab"] !== undefined);
const button = (root: Node, attr: string) => findAll(root, "button").find((b) => b.props[attr] !== undefined)!;
const shell = (pod: string, cluster = "default"): TermTarget => ({ cluster, mode: "shell", ns: "default", pod, container: "app" });

beforeEach(() => {
  vi.useFakeTimers();
  keyListeners = [];
  h.picker = h.upload = h.download = h.confirm = undefined;
  vi.stubGlobal("document", {
    activeElement: null,
    getElementById: () => null,
    querySelector: () => null,
    addEventListener: (t: string, fn: (e: KeyboardEvent) => void) => t === "keydown" && keyListeners.push(fn),
    removeEventListener: (_t: string, fn: (e: KeyboardEvent) => void) => (keyListeners = keyListeners.filter((x) => x !== fn)),
  });
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      disconnect() {}
    },
  );
  vi.stubGlobal("requestAnimationFrame", (fn: () => void) => (fn(), 1));
  vi.stubGlobal("cancelAnimationFrame", () => {});
});
afterEach(() => {
  setTerminalsForTest(undefined);
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("terminal area", () => {
  it("shows a tab per terminal: number, cluster badge in its colour, name, state mark; auto-closes on exit", async () => {
    const t = setup();
    t.m.open(shell("web-0"));
    t.m.open(shell("api-0", "lab"));
    await tick();
    t.streams[0]!.h.onData!(new Uint8Array([1]));
    t.streams[1]!.h.onData!(new Uint8Array([1]));
    await tick();
    const [a, b] = tabs(t.root);
    expect(textOf(a!)).toBe("1prodweb-0/app●×");
    expect(findAll(a!, "span").find((s) => String(s.props.class).includes("term-tab-cluster"))!.props.class).toContain("look-red");
    expect(textOf(b!)).toBe("2labapi-0/app●×");
    // When tab 2 exits, it closes automatically and flashes one toast.
    t.streams[1]!.h.onFrame({ id: "2", t: "exit", code: 0 });
    await tick();
    expect(tabs(t.root)).toHaveLength(1);
    expect(t.flash).toHaveBeenCalledWith("api-0/app: shell ended (exit 0)", "info");
    expect(h.frame.title).toMatchObject({ name: "Terminals", count: "1", scope: "web-0/app" });
    t.dispose();
  });

  it("switches, splits and closes with the Alt keys, even from inside the terminal", async () => {
    const t = setup();
    const [a, b, c] = [t.m.open(shell("a"))!, t.m.open(shell("b"))!, t.m.open(shell("c"))!];
    await tick();
    const e = press("2", "Digit2");
    expect(e.preventDefault).toHaveBeenCalled();
    expect(e.stopPropagation).toHaveBeenCalled();
    expect(t.m.active()).toBe(b);
    press("ArrowLeft", "ArrowLeft");
    expect(t.m.active()).toBe(a);
    press("ArrowRight", "ArrowRight");
    expect(t.m.active()).toBe(b);
    // macOS gives Option+1 as "¡": the physical key counts.
    press("¡", "Digit1");
    expect(t.m.active()).toBe(a);

    press("\\", "Backslash");
    expect(t.m.split()).toBe(true);
    await tick();
    expect(findAll(t.root, "div").filter((d) => d.props["data-term-pane-slot"] !== undefined)).toHaveLength(2);
    expect(findAll(t.root, "div").filter((d) => d.props["data-term-pane"] !== undefined).map((d) => d.props["data-term-pane"])).toEqual([a.id, b.id]);
    press("Tab", "Tab");
    expect(t.m.focusPane()).toBe(1);
    expect(t.m.active()).toBe(b);
    press("o", "KeyO");
    expect(t.m.focusPane()).toBe(0);

    // Alt-w on a running tab asks first.
    press("w", "KeyW");
    expect(h.confirm.title).toBe("Close terminal");
    expect(t.m.tabs()).toHaveLength(3);
    h.confirm.onConfirm();
    expect(t.m.tabs()).toEqual([b, c]);
    expect(t.streams[0]!.handle.close).toHaveBeenCalled();
    // When a tab exits, it closes automatically without prompting.
    t.m.select(c.id);
    t.streams[2]!.h.onFrame({ id: "3", t: "exit", code: 0 });
    expect(t.m.tabs()).toEqual([b]);
    // Other Alt keys and plain keys are not the area's.
    const other = press("q", "KeyQ");
    expect(other.preventDefault).not.toHaveBeenCalled();
    t.dispose();
  });

  it("disables + at the limit and says why; opens the picker below it", async () => {
    const t = setup({ max: 1 });
    t.m.open(shell("a"));
    await tick();
    expect(button(t.root, "data-term-add").props.disabled).toBe(true);
    press("t", "KeyT");
    expect(h.picker).toBeUndefined();
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("too many terminals: at most 1 may run at once"), "warn");
    expect(t.view().hidden).toContain("termNew");
    t.streams[0]!.h.onFrame({ id: "1", t: "exit", code: 0 });
    await tick();
    expect(button(t.root, "data-term-add").props.disabled).toBe(false);
    button(t.root, "data-term-add").props.onClick();
    expect(h.picker).toBeDefined();
    t.dispose();
  });

  it("opens a shell from the picker: one container at once, several through the container picker", async () => {
    const t = setup();
    press("t", "KeyT");
    expect(h.picker.clusters).toBeNull();
    await tick();
    expect(h.picker.clusters.map((c: { id: string }) => c.id)).toEqual(["default", "lab"]);
    h.getObjectJson.mockResolvedValueOnce({ object: { spec: { containers: [{ name: "only" }] } } });
    h.picker.onPick({ cluster: "lab", kind: "pod", ns: "team", name: "api-0" }, "shell");
    await tick();
    expect(h.getObjectJson).toHaveBeenCalledWith("_/v1/pods/team/api-0", { cluster: "lab" });
    expect(t.m.tabs()[0]!.target).toEqual({ cluster: "lab", mode: "shell", ns: "team", pod: "api-0", container: "only" });
    t.dispose();
  });

  it("keeps the terminals running when the area is left", async () => {
    const t = setup();
    const s = t.m.open(shell("a"))!;
    await tick();
    t.streams[0]!.h.onData!(new Uint8Array([1]));
    t.dispose();
    expect(s.state()).toBe("live");
    expect(t.streams[0]!.handle.close).not.toHaveBeenCalled();
    t.streams[0]!.h.onFrame({ id: "1", t: "exit", code: 3 });
    expect(t.flash).toHaveBeenCalledWith("a/app: shell ended (exit 3)", "info");
    expect(t.m.tabs()).toEqual([]);
  });

  it("shows only the new terminal when legacy closed tabs exist", async () => {
    const store = new Map([["k9w.terminals:alice", JSON.stringify({ v: 1, tabs: [shell("a"), shell("b")] })]]);
    const t = setup({ store });
    await tick();
    expect(t.streams).toHaveLength(0);
    expect(tabs(t.root)).toHaveLength(0);
    t.m.open(shell("c"));
    await tick();
    expect(tabs(t.root)).toHaveLength(1);
    expect(textOf(tabs(t.root)[0]!)).toContain("c/app");
    expect(h.frame.title.count).toBe("1");
    t.dispose();
  });

  it("offers ⬆ ⬇ once the server named the terminal's session, and a dropped file goes to the upload dialog", async () => {
    const t = setup();
    t.m.open(shell("a"));
    await tick();
    expect(button(t.root, "data-term-upload-btn").props.disabled).toBe(true);
    t.streams[0]!.h.onTerm!({ id: "1", t: "term", session: "tok", cluster: "default", ns: "team", pod: "api-0", container: "" });
    await tick();
    // Named, but not running yet: the shell has not printed.
    expect(button(t.root, "data-term-upload-btn").props.disabled).toBe(true);
    t.streams[0]!.h.onData!(new Uint8Array([36]));
    await tick();
    expect(button(t.root, "data-term-upload-btn").props.disabled).toBe(false);
    button(t.root, "data-term-download-btn").props.onClick();
    expect(h.download).toMatchObject({ label: "a/app", target: { token: "tok", cluster: "default" }, maxBytes: 4096 });
    h.download.onDone("downloaded /tmp/x (1 B)", "ok");
    expect(t.flash).toHaveBeenCalledWith("a/app: downloaded /tmp/x (1 B)", "ok");
    const pane = findAll(t.root, "div").find((d) => d.props["data-term-pane"] !== undefined)!;
    const f = { name: "x.txt" };
    pane.props.onDrop({ dataTransfer: { files: [f] }, preventDefault() {} });
    expect(h.upload).toMatchObject({ target: { token: "tok" }, maxBytes: 4096 });
    expect(h.add).toHaveBeenCalledWith([{ file: f }], 4096);
    // A second drop goes to the popover that is open.
    const open = h.upload;
    pane.props.onDrop({ dataTransfer: { files: [f] }, preventDefault() {} });
    expect(h.upload).toBe(open);
    expect(h.add).toHaveBeenCalledTimes(2);
    t.dispose();
  });

  it("shows the debug progress, then the node tip; Esc cancels a debug session that starts", async () => {
    const t = setup();
    const s = t.m.open({ cluster: "default", mode: "node", node: "n1", image: "busybox:1.36", profile: "general" })!;
    await tick();
    t.streams[0]!.h.onFrame({ id: "1", t: "debugStatus", text: "pulling image" });
    await tick();
    expect(textOf(t.root)).toContain("pulling image");
    expect(h.frame.title.hint).toBe("<esc>/<ctrl-c> cancel");
    t.streams[0]!.h.onFrame({ id: "1", t: "debugReady", ns: "k9w-debug", pod: "node-debugger", container: "debugger" });
    await tick();
    expect(textOf(t.root)).toContain("<<K9w-Debug>> Pod: k9w-debug/node-debugger | Container: debugger");
    expect(textOf(findAll(t.root, "div").find((d) => d.props["data-shell-tip"] === "node")!)).toContain("chroot /host bash --norc");
    expect(s.state()).toBe("live");

    const s2 = t.m.open({ cluster: "default", mode: "node", node: "n2", image: "busybox:1.36", profile: "general" })!;
    await tick();
    press("Escape", "Escape", { altKey: false });
    expect(t.m.tabs()).toEqual([s]);
    expect(t.flash).toHaveBeenCalledWith("debug session cancelled", "info");
    expect(s2.state()).not.toBe("live");
    t.dispose();
  });

  it("leaves with the exit chord and Esc, an empty area says how to open a terminal", async () => {
    const t = setup();
    await tick();
    expect(textOf(t.root)).toContain("No terminals. alt-t or + opens one");
    t.view().act({ action: "escape", keys: ["Escape"], help: "", ctx: "ended", group: "general" }, {} as KeyboardEvent);
    expect(t.back).toHaveBeenCalledTimes(1);
    t.m.open(shell("a"));
    await tick();
    expect(t.view().ctxs).toEqual(["global", "term", "shell"]);
    t.view().act({ action: "leave", keys: ["C-S-x"], help: "", ctx: "shell", group: "general" }, {} as KeyboardEvent);
    expect(t.back).toHaveBeenCalledTimes(2);
    t.dispose();
  });
});
