import { describe, expect, it, vi } from "vitest";
import { createTerminalManager, debugLaunchOf, isTermChord, shellEndText, tabLabel, targetOfDebug, type TermDeps, type TermTarget } from "./sessions";
import { storeKey } from "./persist";
import type { StreamHandlers } from "../ws/client";

function fakeTerm() {
  const t = {
    keyHandler: undefined as ((e: KeyboardEvent) => boolean) | undefined,
    data: undefined as ((d: string) => void) | undefined,
    binary: undefined as ((d: string) => void) | undefined,
    resize: undefined as ((r: { cols: number; rows: number }) => void) | undefined,
    options: {} as Record<string, unknown>,
    focus: vi.fn(),
    blur: vi.fn(),
    screen: "normal",
    reset: vi.fn(),
    write: vi.fn(),
    fit: vi.fn(),
    dispose: vi.fn(),
    retheme: vi.fn(),
  };
  const term = {
    term: {
      cols: 100,
      rows: 30,
      options: t.options,
      focus: t.focus,
      blur: t.blur,
      get buffer() {
        return { active: { type: t.screen } };
      },
      reset: t.reset,
      write: t.write,
      attachCustomKeyEventHandler: (fn: (e: KeyboardEvent) => boolean) => (t.keyHandler = fn),
      onData: (fn: (d: string) => void) => (t.data = fn),
      onBinary: (fn: (d: string) => void) => (t.binary = fn),
      onResize: (fn: (r: { cols: number; rows: number }) => void) => (t.resize = fn),
    },
    fit: t.fit,
    write: t.write,
    handleKey: () => true,
    dispose: t.dispose,
    retheme: t.retheme,
  };
  return { t, term };
}

function memStore() {
  const m = new Map<string, string>();
  return { m, getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v), removeItem: (k: string) => void m.delete(k) };
}

function harness(o: { max?: number; store?: ReturnType<typeof memStore>; user?: string; stepUp?: () => Promise<boolean>; xtermFails?: boolean } = {}) {
  const streams: { cluster: string; open: any; h: StreamHandlers; handle: { id: string; sendData: ReturnType<typeof vi.fn>; resize: ReturnType<typeof vi.fn>; close: ReturnType<typeof vi.fn> } }[] = [];
  const clients: Record<string, { start: ReturnType<typeof vi.fn>; stop: ReturnType<typeof vi.fn>; sessionReplaced: ReturnType<typeof vi.fn> }> = {};
  const terms: ReturnType<typeof fakeTerm>[] = [];
  const parked: unknown[] = [];
  const store = o.store ?? memStore();
  const deps: TermDeps = {
    client: (cluster) => {
      const c = {
        openStream: (open: any, h: StreamHandlers) => {
          const handle = { id: String(streams.length + 1), sendData: vi.fn(), resize: vi.fn(), close: vi.fn() };
          streams.push({ cluster, open, h, handle });
          return handle;
        },
        start: vi.fn(),
        stop: vi.fn(),
        sessionReplaced: vi.fn(),
      };
      clients[cluster] = c;
      return c;
    },
    loadXterm: async () => {
      if (o.xtermFails) throw new Error("chunk failed");
      return {
        createTerm: () => {
          const f = fakeTerm();
          terms.push(f);
          return f.term as any;
        },
      };
    },
    makeHost: () => ({ parentNode: null, remove: vi.fn() }) as unknown as HTMLElement,
    park: (h) => void parked.push(h),
    stepUp: o.stepUp ?? (async () => false),
    storage: () => store,
    base: "",
  };
  const m = createTerminalManager(deps);
  const flash = vi.fn();
  m.configure({ username: o.user ?? "alice", maxSessions: o.max ?? 8, fileMaxBytes: 1024, flash, nodeNamespace: () => "k9w-debug" });
  return { m, streams, clients, terms, flash, store, parked };
}

const flush = () => new Promise((r) => setTimeout(r, 0));
const shell = (pod = "web-0", cluster = "default"): TermTarget => ({ cluster, mode: "shell", ns: "default", pod, container: "app" });
const node = (n = "node-1", cluster = "default"): TermTarget => ({ cluster, mode: "node", node: n, image: "busybox:1.36", profile: "general" });

describe("terminal session manager", () => {
  it("runs a shell: stream, input, output, resize, the term frame, then the exit keeps the tab with its scrollback", async () => {
    const t = harness();
    const s = t.m.open(shell())!;
    expect(s.state()).toBe("loading");
    await flush();
    expect(s.state()).toBe("starting");
    expect(t.streams[0]!.open).toMatchObject({ op: "exec", ns: "default", pod: "web-0", container: "app", cols: 100, rows: 30, command: ["/bin/sh", "-c", expect.any(String), "k9w", "web-0"] });
    expect(t.clients.default!.start).toHaveBeenCalled();
    const { h, handle } = t.streams[0]!;
    h.onData!(new Uint8Array([65]));
    expect(s.state()).toBe("live");
    expect(t.terms[0]!.t.write).toHaveBeenCalledWith(new Uint8Array([65]));
    t.terms[0]!.t.data!("ls\n");
    expect(handle.sendData).toHaveBeenCalledWith("ls\n");
    t.terms[0]!.t.binary!("AB");
    expect(handle.sendData).toHaveBeenCalledWith(new Uint8Array([65, 66]));
    t.terms[0]!.t.resize!({ cols: 120, rows: 40 });
    expect(handle.resize).toHaveBeenCalledWith(120, 40);
    expect(h.onReconnect!()).toBeNull();
    h.onTerm!({ id: "1", t: "term", session: "tok-1", cluster: "default", ns: "team", pod: "api-0", container: "" });
    expect(s.fileToken()).toBe("tok-1");

    h.onFrame({ id: "1", t: "exit", code: 0 });
    expect(s.state()).toBe("ended");
    expect(t.m.tabs()).toEqual([]);
    expect(t.terms[0]!.t.options.disableStdin).toBe(true);
    expect(t.terms[0]!.t.dispose).toHaveBeenCalled();
    expect(t.flash).toHaveBeenCalledWith("web-0/app: shell ended (exit 0)", "info");
    // The last stream of the cluster ended: its socket goes.
    expect(t.clients.default!.stop).toHaveBeenCalled();
    // A late frame of the old stream is ignored.
    h.onFrame({ id: "1", t: "exit", code: 1 });
    expect(t.flash).toHaveBeenCalledTimes(1);
  });

  it("keeps a session running while no pane shows it (attach / detach parks the host)", async () => {
    const t = harness();
    const s = t.m.open(shell())!;
    await flush();
    const el = { appendChild: vi.fn((n: any) => (n.parentNode = el)) } as unknown as HTMLElement;
    t.m.attach(s.id, el);
    expect((el as any).appendChild).toHaveBeenCalledWith(s.host);
    t.m.detach(s.id, el);
    expect(t.parked).toEqual([s.host]);
    expect(t.streams[0]!.handle.close).not.toHaveBeenCalled();
    t.streams[0]!.h.onData!(new Uint8Array([66]));
    expect(t.terms[0]!.t.write).toHaveBeenCalledWith(new Uint8Array([66]));
    expect(s.state()).toBe("live");
  });

  it("ends a shell that was live with the shell view's texts and flashes them", async () => {
    const cases: [string, string, string][] = [
      ["disconnected", "", "session ended: connection to the server was lost"],
      ["idle_timeout", "", "session closed by the server: no input for too long (idle timeout)"],
      ["access_removed", "revoked", "shell closed: revoked"],
      ["max_lifetime", "too old", "too old"],
      ["", 'exec: "/bin/sh": executable file not found', "no shell in this container: /bin/sh was not found"],
    ];
    for (const [reason, message, text] of cases) {
      const t = harness();
      const s = t.m.open(shell())!;
      await flush();
      t.streams[0]!.h.onData!(new Uint8Array([36]));
      t.streams[0]!.h.onFrame({ id: "1", t: "err", code: 400, reason: reason || undefined, message });
      expect(s.state()).toBe("ended");
      expect(s.endText()).toBe(text);
      expect(t.flash).toHaveBeenCalledWith(`web-0/app: ${text}`, "err");
    }
    expect(shellEndText("feature_disabled", 403, "")).toBe("shell is disabled on this server (features.exec is false)");
  });

  it("removes a shell refused before it went live, flashes why, and leaves the area it was opened for", async () => {
    const t = harness();
    const leave = vi.fn();
    t.m.setLeave(leave);
    const keep = t.m.open(shell())!;
    await flush();
    t.streams[0]!.h.onData!(new Uint8Array([36]));
    const s = t.m.open(shell())!;
    await flush();
    t.streams[1]!.h.onFrame({ id: "2", t: "err", code: 400, message: 'exec: "/bin/sh": executable file not found' });
    expect(t.m.tabs()).toEqual([keep]);
    expect(s.disposed).toBe(true);
    expect(t.flash).toHaveBeenCalledWith("web-0/app: no shell in this container: /bin/sh was not found", "err");
    expect(leave).toHaveBeenCalledTimes(1);
    // A refusal while another tab is shown keeps the user where they are.
    const s3 = t.m.open(shell(), { activate: false })!;
    await flush();
    t.streams[2]!.h.onFrame({ id: "3", t: "err", code: 403, reason: "rbac", message: "forbidden" });
    expect(t.m.tabs()).toEqual([keep]);
    expect(s3.disposed).toBe(true);
    expect(leave).toHaveBeenCalledTimes(1);
  });

  it("leaves once the area shows up when the refusal came first", async () => {
    const t = harness();
    t.m.open(shell());
    await flush();
    t.streams[0]!.h.onFrame({ id: "1", t: "err", code: 403, reason: "rbac", message: "forbidden" });
    expect(t.m.tabs()).toEqual([]);
    const leave = vi.fn();
    t.m.setLeave(leave);
    await flush();
    expect(leave).toHaveBeenCalledTimes(1);
  });

  it("runs a debug session: progress lines, ready, and the cleanup on its end", async () => {
    const t = harness();
    const s = t.m.open({ cluster: "default", mode: "copy", ns: "default", pod: "web-0", image: "busybox:1.36", profile: "general" })!;
    await flush();
    expect(t.streams[0]!.open).toEqual({ op: "debug", mode: "copy", ns: "default", pod: "web-0", image: "busybox:1.36", profile: "general", cols: 100, rows: 30 });
    expect(t.terms[0]!.t.options.disableStdin).toBe(true);
    const { h } = t.streams[0]!;
    h.onFrame({ id: "1", t: "debugStatus", text: "pulling image" });
    h.onFrame({ id: "1", t: "debugStatus", text: "starting" });
    expect(s.statusLines()).toEqual(["pulling image", "starting"]);
    expect(s.state()).toBe("starting");
    // Bytes before the ready frame do not make a debug tab live.
    h.onData!(new Uint8Array([1]));
    expect(s.state()).toBe("starting");
    h.onFrame({ id: "1", t: "debugReady", ns: "default", pod: "web-0-debug", container: "debugger" });
    expect(s.state()).toBe("live");
    expect(s.ready()).toEqual({ ns: "default", pod: "web-0-debug", container: "debugger" });
    expect(t.terms[0]!.t.options.disableStdin).toBe(false);
    h.onFrame({ id: "1", t: "exit", code: 0, cleanup: "deleted" });
    expect(s.state()).toBe("ended");
    expect(s.cleanupText()).toBe("Debug pod deleted.");
    expect(t.flash).toHaveBeenCalledWith("debug web-0: Debug session ended (exit 0). Debug pod deleted.", "ok");

    // A refusal says why, with the cleanup, and keeps the tab.
    const s2 = t.m.open(node())!;
    await flush();
    t.streams[1]!.h.onFrame({ id: "2", t: "err", code: 403, reason: "pull_failed", message: "ImagePullBackOff", cleanup: "failed" });
    expect(s2.state()).toBe("ended");
    expect(s2.endText()).toContain("failed to pull debug image: ImagePullBackOff");
    expect(s2.cleanupText()).toBe("Failed to delete the debug pod; it will stop when its TTL expires.");
  });

  it("asks for a step-up and opens the stream again, or ends when it is cancelled", async () => {
    const ok = harness({ stepUp: async () => true });
    const s = ok.m.open(shell())!;
    await flush();
    const fitStates: string[] = [];
    ok.terms[0]!.t.fit.mockImplementation(() => void fitStates.push(s.state()));
    ok.streams[0]!.h.onFrame({ id: "1", t: "err", code: 401, reason: "stepup_required", message: "verify" });
    expect(s.state()).toBe("stepup");
    await flush();
    expect(ok.streams).toHaveLength(2);
    expect(s.state()).toBe("starting");
    // Measured without the step-up notice, so the shell starts at its final size.
    expect(fitStates.at(-1)).toBe("starting");

    const no = harness({ stepUp: async () => false });
    const s2 = no.m.open(shell())!;
    await flush();
    no.streams[0]!.h.onFrame({ id: "1", t: "err", code: 401, reason: "stepup_required", message: "verify" });
    await flush();
    // Cancelled before the shell ever ran: no tab stays.
    expect(no.m.tabs()).toEqual([]);
    expect(s2.disposed).toBe(true);
    expect(no.flash).toHaveBeenCalledWith("web-0/app: shell needs a recent two-factor verification (step-up cancelled)", "err");
  });

  it("refuses over the limit, and removes a tab the server refused for its limit", async () => {
    const t = harness({ max: 2 });
    t.m.open(shell("a"));
    t.m.open(shell("b"));
    expect(t.m.atLimit()).toBe(true);
    expect(t.m.open(shell("c"))).toBeNull();
    expect(t.m.tabs()).toHaveLength(2);
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("too many terminals: at most 2"), "warn");
    await flush();
    // An ended tab does not count.
    t.streams[0]!.h.onFrame({ id: "1", t: "exit", code: 0 });
    expect(t.m.atLimit()).toBe(false);
    const c = t.m.open(shell("c"))!;
    await flush();
    t.streams[2]!.h.onFrame({ id: "3", t: "err", code: 429, reason: "too_many_terminals", message: "at most 2 terminals at once; close one" });
    expect(t.m.tabs()).not.toContain(c);
    expect(t.flash).toHaveBeenLastCalledWith("at most 2 terminals at once; close one", "warn");
  });

  it("closes a tab: its stream ends, its xterm goes, a neighbour takes the pane, the ephemeral note is said", async () => {
    const t = harness();
    const a = t.m.open(shell("a"))!;
    const e = t.m.open({ cluster: "default", mode: "ephemeral", ns: "default", pod: "b", image: "busybox:1.36", profile: "general", target: "app" })!;
    const c = t.m.open(shell("c"))!;
    await flush();
    t.m.select(e.id);
    t.streams[1]!.h.onFrame({ id: "2", t: "debugReady", ns: "default", pod: "b", container: "debugger-1" });
    t.m.close(e.id);
    expect(t.streams[1]!.handle.close).toHaveBeenCalled();
    expect(t.terms[1]!.t.dispose).toHaveBeenCalled();
    expect(t.flash).toHaveBeenCalledWith(expect.stringContaining("the ephemeral container stays in the pod"), "info");
    expect(t.m.tabs()).toEqual([a, c]);
    expect(t.m.active()).toBe(c);
    t.m.close(c.id);
    expect(t.m.active()).toBe(a);
    t.m.close(a.id);
    expect(t.m.active()).toBeUndefined();
    expect(t.clients.default!.stop).toHaveBeenCalled();
  });

  it("switches tabs and splits the area in two panes", async () => {
    const t = harness();
    const [a, b, c] = [t.m.open(shell("a"))!, t.m.open(shell("b"))!, t.m.open(shell("c"))!];
    expect(t.m.active()).toBe(c);
    t.m.selectIndex(1);
    expect(t.m.active()).toBe(a);
    t.m.step(-1);
    expect(t.m.active()).toBe(c);
    t.m.step(1);
    expect(t.m.active()).toBe(a);
    t.m.selectIndex(9);
    expect(t.m.active()).toBe(a);

    t.m.toggleSplit();
    expect(t.m.split()).toBe(true);
    expect(t.m.panes()).toEqual([a.id, b.id]);
    expect(t.m.focusPane()).toBe(0);
    t.m.otherPane();
    expect(t.m.focusPane()).toBe(1);
    expect(t.m.active()).toBe(b);
    t.m.select(c.id);
    expect(t.m.panes()).toEqual([a.id, c.id]);
    // The tab of the other pane: the focus moves there.
    t.m.select(a.id);
    expect(t.m.focusPane()).toBe(0);
    expect(t.m.panes()).toEqual([a.id, c.id]);
    // A closed pane tab is replaced by one the other pane does not show.
    t.m.close(c.id);
    expect(t.m.panes()).toEqual([a.id, b.id]);
    t.m.close(b.id);
    // One tab left: back to one pane.
    expect(t.m.split()).toBe(false);
    expect(t.m.panes()).toEqual([a.id, null]);
    t.m.otherPane();
    expect(t.m.focusPane()).toBe(0);
    t.m.toggleSplit();
    expect(t.m.panes()).toEqual([a.id, null]);
    t.m.toggleSplit();
    expect(t.m.split()).toBe(false);
  });

  it("discards saved targets on reload and keeps new sessions in memory", async () => {
    const store = memStore();
    store.m.set(storeKey("alice"), JSON.stringify({ v: 1, tabs: [shell("a"), node("n1", "lab")] }));
    const t = harness({ store });
    expect(t.m.tabs()).toHaveLength(0);
    expect(t.m.active()).toBeUndefined();
    expect(t.streams).toHaveLength(0);
    t.m.open(shell("b"));
    await flush();
    expect(store.m.has(storeKey("alice"))).toBe(false);
    expect(harness({ store }).m.tabs()).toHaveLength(0);
  });

  it("drops another account's tabs when the account changes, and ends every stream on sign-out", async () => {
    const t = harness();
    t.m.open(shell("a"));
    await flush();
    t.m.configure({ username: "bob" });
    expect(t.m.tabs()).toHaveLength(0);
    expect(t.streams[0]!.handle.close).toHaveBeenCalled();
    t.m.open(shell("b"));
    await flush();
    t.m.closeAll();
    expect(t.streams[1]!.handle.close).toHaveBeenCalled();
    expect(t.m.tabs()).toHaveLength(0);
  });

  it("leaves on the exit chord and keeps the tab keys from the terminal", async () => {
    const t = harness();
    const leave = vi.fn();
    t.m.setLeave(leave);
    t.m.open(shell());
    await flush();
    const kh = t.terms[0]!.t.keyHandler!;
    const ev = (o: Partial<KeyboardEvent>) => ({ key: "x", code: "", ctrlKey: false, shiftKey: false, altKey: false, metaKey: false, type: "keydown", preventDefault: vi.fn(), ...o }) as unknown as KeyboardEvent;
    expect(kh(ev({ key: "X", ctrlKey: true, shiftKey: true }))).toBe(false);
    expect(leave).toHaveBeenCalledTimes(1);
    expect(kh(ev({ key: "X", ctrlKey: true, shiftKey: true, type: "keyup" }))).toBe(false);
    expect(leave).toHaveBeenCalledTimes(1);
    expect(kh(ev({ key: "2", code: "Digit2", altKey: true }))).toBe(false);
    expect(kh(ev({ key: "a" }))).toBe(true);
    expect(isTermChord(ev({ key: "\\", code: "Backslash", altKey: true }))).toBe(true);
    expect(isTermChord(ev({ key: "q", code: "KeyQ", altKey: true }))).toBe(false);
  });

  it("Esc at the prompt leaves the input; a full-screen program keeps it", async () => {
    const t = harness();
    t.m.open(shell());
    await flush();
    const f = t.terms[0]!.t;
    const ev = (o: Partial<KeyboardEvent> = {}) => ({ key: "Escape", code: "Escape", ctrlKey: false, shiftKey: false, altKey: false, metaKey: false, type: "keydown", preventDefault: vi.fn(), stopPropagation: vi.fn(), ...o }) as unknown as KeyboardEvent;
    const down = ev();
    expect(f.keyHandler!(down)).toBe(false);
    expect(f.blur).toHaveBeenCalledTimes(1);
    expect(down.stopPropagation).toHaveBeenCalled(); // else the page's Esc goes straight back in
    expect(f.keyHandler!(ev({ type: "keyup" }))).toBe(false);
    expect(f.keyHandler!(ev({ isComposing: true }))).toBe(true);
    f.screen = "alternate"; // vim, less
    expect(f.keyHandler!(ev())).toBe(true);
    expect(f.blur).toHaveBeenCalledTimes(1);
  });

  it("says when the terminal code cannot load, re-themes, and passes a replaced session on", async () => {
    const t = harness({ xtermFails: true });
    const s = t.m.open(shell())!;
    await flush();
    expect(s.state()).toBe("ended");
    expect(s.endText()).toBe("cannot load the terminal: chunk failed");

    const u = harness();
    u.m.open(shell());
    await flush();
    u.m.retheme();
    expect(u.terms[0]!.t.retheme).toHaveBeenCalled();
    u.m.sessionReplaced();
    expect(u.clients.default!.sessionReplaced).toHaveBeenCalled();
  });

  it("names tabs and maps debug launches both ways", () => {
    expect(tabLabel(shell())).toBe("web-0/app");
    expect(tabLabel({ cluster: "default", mode: "shell", ns: "d", pod: "p" })).toBe("p");
    expect(tabLabel(node())).toBe("node/node-1");
    expect(tabLabel({ cluster: "default", mode: "ephemeral", ns: "d", pod: "p", target: "app", image: "i", profile: "general" })).toBe("debug p/app");
    const d = { op: "debug" as const, mode: "ephemeral" as const, ns: "d", pod: "p", image: "i", profile: "general" as const, target: "app", command: ["sh"] };
    expect(debugLaunchOf(targetOfDebug("lab", d))).toEqual(d);
    expect(targetOfDebug("lab", d).cluster).toBe("lab");
  });
});
