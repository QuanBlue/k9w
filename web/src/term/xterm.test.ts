import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { clearShellHistory } from "./suggest";

const h = vi.hoisted(() => ({
  fitSpy: vi.fn(),
  loadAddonSpy: vi.fn(),
  openSpy: vi.fn(),
  writeSpy: vi.fn(),
  disposeSpy: vi.fn(),
  lastTermOpts: undefined as Record<string, unknown> | undefined,
  lastTermInstance: undefined as any,
}));

vi.mock("@xterm/xterm", () => ({
  Terminal: class MockTerminal {
    options: Record<string, unknown>;
    cols = 80;
    rows = 24;
    element: { querySelector: (sel: string) => unknown } | undefined;
    buffer: {
      active: {
        type: "normal" | "alternate";
        cursorX: number;
        cursorY: number;
        baseY: number;
        viewportY: number;
        getLine: (y: number) => { isWrapped: boolean; translateToString: (trimRight?: boolean, s?: number, e?: number) => string } | undefined;
      };
      onBufferChange: (cb: (b: { type: "normal" | "alternate" }) => void) => { dispose: () => void };
    };
    dataCb?: (d: string) => void;
    binaryCb?: (d: string) => void;
    writeParsedCb?: () => void;
    cursorMoveCb?: () => void;
    scrollCb?: () => void;
    resizeCb?: () => void;
    bufferChangeCb?: (b: { type: "normal" | "alternate" }) => void;
    lineText = "";

    loadAddon = h.loadAddonSpy;
    open = h.openSpy;
    write = h.writeSpy;
    dispose = h.disposeSpy;

    onData = (cb: (d: string) => void) => {
      this.dataCb = cb;
      return { dispose: vi.fn() };
    };
    onBinary = (cb: (d: string) => void) => {
      this.binaryCb = cb;
      return { dispose: vi.fn() };
    };
    onWriteParsed = (cb: () => void) => {
      this.writeParsedCb = cb;
      return { dispose: vi.fn() };
    };
    onCursorMove = (cb: () => void) => {
      this.cursorMoveCb = cb;
      return { dispose: vi.fn() };
    };
    onScroll = (cb: () => void) => {
      this.scrollCb = cb;
      return { dispose: vi.fn() };
    };
    onResize = (cb: () => void) => {
      this.resizeCb = cb;
      return { dispose: vi.fn() };
    };

    constructor(opts: Record<string, unknown>) {
      this.options = { ...opts };
      h.lastTermOpts = opts;
      h.lastTermInstance = this;
      const self = this;
      this.buffer = {
        active: {
          type: "normal",
          cursorX: 0,
          cursorY: 0,
          baseY: 0,
          viewportY: 0,
          getLine: (y: number) =>
            y === 0
              ? {
                  isWrapped: false,
                  translateToString: (trim?: boolean, s = 0, e?: number) => {
                    const sub = self.lineText.slice(s, e);
                    return trim ? sub.replace(/\s+$/, "") : sub;
                  },
                }
              : undefined,
        },
        onBufferChange: (cb) => {
          self.bufferChangeCb = cb;
          return { dispose: vi.fn() };
        },
      };
    }
  },
}));

vi.mock("@xterm/addon-fit", () => ({
  FitAddon: class MockFitAddon {
    fit = h.fitSpy;
  },
}));

vi.mock("@xterm/xterm/css/xterm.css", () => ({}));

const colors: Record<string, string> = {};
vi.mock("../theme", () => ({
  cssColor: (name: string) => colors[name] ?? `var(${name})`,
}));

import { createTerm, termTheme } from "./xterm";

function makeMockGhostEl() {
  return {
    className: "",
    textContent: "",
    style: {} as Record<string, string>,
    attrs: {} as Record<string, string>,
    setAttribute(k: string, v: string) {
      this.attrs[k] = v;
    },
    remove: vi.fn(),
  };
}

beforeEach(() => {
  vi.useFakeTimers();
  clearShellHistory();
  h.fitSpy.mockReset();
  h.loadAddonSpy.mockReset();
  h.openSpy.mockReset();
  h.writeSpy.mockReset();
  h.disposeSpy.mockReset();
  h.lastTermOpts = undefined;
  h.lastTermInstance = undefined;
  for (const k of Object.keys(colors)) delete colors[k];
  vi.stubGlobal("document", { body: {} });
  vi.stubGlobal("getComputedStyle", () => ({ fontFamily: "JetBrains Mono" }));
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("termTheme", () => {
  it("reads base and ANSI/bright --term-* CSS variables", () => {
    colors["--term-bg"] = "#111111";
    colors["--term-fg"] = "#eeeeee";
    colors["--term-cursor"] = "#ff0000";
    colors["--term-sel"] = "#333333";
    colors["--term-red"] = "#aa0000";
    colors["--term-bright-red"] = "#ff5555";

    const t = termTheme();
    expect(t.background).toBe("#111111");
    expect(t.foreground).toBe("#eeeeee");
    expect(t.cursor).toBe("#ff0000");
    expect(t.cursorAccent).toBe("#111111");
    expect(t.selectionBackground).toBe("#333333");
    expect(t.red).toBe("#aa0000");
    expect(t.brightRed).toBe("#ff5555");
    expect(t.brightWhite).toBe("var(--term-bright-white)");
  });
});

describe("createTerm", () => {
  it("mounts Terminal with FitAddon and supports fit, retheme, and dispose", () => {
    const el = {} as HTMLElement;
    const handle = createTerm(el);

    expect(h.lastTermOpts?.fontFamily).toBe("JetBrains Mono");
    expect(h.lastTermOpts?.fontSize).toBe(13);
    expect(h.lastTermOpts?.scrollback).toBe(2000);
    expect(h.loadAddonSpy).toHaveBeenCalledTimes(1);
    expect(h.openSpy).toHaveBeenCalledWith(el);

    handle.fit();
    expect(h.fitSpy).toHaveBeenCalledTimes(1);

    // fit swallows layout errors when element is not laid out yet
    h.fitSpy.mockImplementationOnce(() => {
      throw new Error("not laid out");
    });
    expect(() => handle.fit()).not.toThrow();

    colors["--term-bg"] = "#000000";
    handle.retheme();
    expect((h.lastTermInstance!.options.theme as { background: string }).background).toBe("#000000");

    handle.dispose();
    expect(h.disposeSpy).toHaveBeenCalledTimes(1);
  });

  it("renders aligned ghost suggestions, accepts on Tab/ArrowRight, passes Tab through when empty, and dismisses on Esc", () => {
    const ghostEl = makeMockGhostEl();
    const screenEl = {
      clientWidth: 800,
      clientHeight: 360,
      appendChild: vi.fn(),
    };
    vi.stubGlobal("document", {
      body: {},
      createElement: () => ghostEl,
    });
    h.openSpy.mockImplementationOnce(() => {
      h.lastTermInstance!.element = { querySelector: (sel: string) => (sel === ".xterm-screen" ? screenEl : null) };
    });

    const sendData = vi.fn();
    const handle = createTerm({} as HTMLElement, {
      context: "container",
      targetKey: "u:c:exec:default/web-0:app",
      sendData,
    });
    const inst = h.lastTermInstance!;
    expect(screenEl.appendChild).toHaveBeenCalledWith(ghostEl);
    expect(ghostEl.className).toBe("term-ghost");

    // Simulate prompt + echoed typing "cat /et"
    inst.lineText = "root@web-0:/# cat /et";
    inst.buffer.active.cursorX = inst.lineText.length;
    inst.dataCb!("cat /et");
    inst.writeParsedCb!();

    expect(ghostEl.style.display).toBe("block");
    expect(ghostEl.textContent).toBe("c/os-release");
    expect(ghostEl.style.left).toBe("210px"); // 21 * (800/80)
    expect(ghostEl.style.top).toBe("0px");

    // Tab accepts the remaining characters and prevents focus movement
    const pd = vi.fn();
    expect(handle.handleKey({ key: "Tab", type: "keydown", ctrlKey: false, altKey: false, metaKey: false, shiftKey: false, preventDefault: pd } as any)).toBe(false);
    expect(pd).toHaveBeenCalledTimes(1);
    expect(sendData).toHaveBeenCalledWith("c/os-release");
    expect(ghostEl.style.display).toBe("none");
    // Keyup for consumed Tab is also suppressed
    expect(handle.handleKey({ key: "Tab", type: "keyup", ctrlKey: false, altKey: false, metaKey: false, shiftKey: false, preventDefault: pd } as any)).toBe(false);

    // Run the command (Enter) so it enters in-memory history, then test Tab pass-through on unknown prefix
    inst.dataCb!("\r");
    inst.lineText = "root@web-0:/# zzz";
    inst.buffer.active.cursorX = inst.lineText.length;
    inst.dataCb!("zzz");
    inst.writeParsedCb!();
    expect(ghostEl.style.display).toBe("none");

    // With no suggestion showing, Tab calls preventDefault (keeps focus in terminal) and returns true (goes to remote shell)
    const pd2 = vi.fn();
    expect(handle.handleKey({ key: "Tab", type: "keydown", ctrlKey: false, altKey: false, metaKey: false, shiftKey: false, preventDefault: pd2 } as any)).toBe(true);
    expect(pd2).toHaveBeenCalledTimes(1);

    // ArrowRight at end of line accepts when suggestion is showing
    inst.dataCb!("\r");
    inst.lineText = "root@web-0:/# ls";
    inst.buffer.active.cursorX = inst.lineText.length;
    inst.dataCb!("ls");
    inst.writeParsedCb!();
    expect(ghostEl.textContent).toBe(" -la");

    const pd3 = vi.fn();
    expect(handle.handleKey({ key: "ArrowRight", type: "keydown", ctrlKey: false, altKey: false, metaKey: false, shiftKey: false, preventDefault: pd3 } as any)).toBe(false);
    expect(sendData).toHaveBeenLastCalledWith(" -la");
    expect(handle.handleKey({ key: "ArrowRight", type: "keyup", ctrlKey: false, altKey: false, metaKey: false, shiftKey: false, preventDefault: pd3 } as any)).toBe(false);

    // Esc dismisses an active suggestion without sending Esc to the remote shell; when hidden, Esc passes through
    inst.dataCb!("\r");
    inst.lineText = "root@web-0:/# ca";
    inst.buffer.active.cursorX = inst.lineText.length;
    inst.dataCb!("ca");
    inst.writeParsedCb!();
    expect(ghostEl.textContent).toBe("t /etc/os-release"); // from history!

    const pdEsc = vi.fn();
    expect(handle.handleKey({ key: "Escape", type: "keydown", ctrlKey: false, altKey: false, metaKey: false, shiftKey: false, preventDefault: pdEsc } as any)).toBe(false);
    expect(ghostEl.style.display).toBe("none");
    expect(handle.handleKey({ key: "Escape", type: "keyup", ctrlKey: false, altKey: false, metaKey: false, shiftKey: false, preventDefault: pdEsc } as any)).toBe(false);
    expect(handle.handleKey({ key: "Escape", type: "keydown", ctrlKey: false, altKey: false, metaKey: false, shiftKey: false, preventDefault: pdEsc } as any)).toBe(true);

    // Suppresses while shell is printing output with newlines, then resumes when quiet
    inst.dataCb!("\r");
    inst.lineText = "root@web-0:/# env";
    inst.buffer.active.cursorX = inst.lineText.length;
    inst.dataCb!("en");
    inst.lineText = "root@web-0:/# en";
    inst.buffer.active.cursorX = inst.lineText.length;
    handle.write(new Uint8Array([108, 105, 110, 101, 10])); // "line\n"
    expect(ghostEl.style.display).toBe("none");
    vi.advanceTimersByTime(200);
    expect(ghostEl.style.display).toBe("block");

    // Alternate screen suppresses suggestions
    inst.buffer.active.type = "alternate";
    inst.bufferChangeCb!({ type: "alternate" });
    expect(ghostEl.style.display).toBe("none");

    handle.dispose();
    expect(ghostEl.remove).toHaveBeenCalledTimes(1);
  });
});
