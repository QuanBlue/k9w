/// <reference types="node" />
import { readFileSync } from "node:fs";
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

  it("ensures blue and brightBlue have readable WCAG contrast against background on every dark theme", () => {
    const styles = readFileSync(new URL("../styles.css", import.meta.url), "utf8");
    const themesCss = readFileSync(new URL("../themes.css", import.meta.url), "utf8");
    const decls = (body: string) =>
      [...body.replace(/\/\*[\s\S]*?\*\//g, "").matchAll(/(--[\w-]+|color-scheme):\s*([^;]+);/g)].map(
        (m) => [m[1]!, m[2]!.trim()] as const,
      );
    const lightDarkDark = (v: string) => {
      const m = v.match(/^light-dark\((.*)\)$/);
      if (!m) return v;
      let d = 0;
      for (let i = 0; i < m[1]!.length; i++) {
        if (m[1]![i] === "(") d++;
        else if (m[1]![i] === ")") d--;
        else if (m[1]![i] === "," && d === 0) return m[1]!.slice(i + 1).trim();
      }
      return v;
    };
    const darkPalettes = new Map<string, Map<string, string>>();
    const defStart = styles.indexOf(':root,\n[data-theme="k9s"],\n[data-theme="k9w-light"] {');
    const defBody = styles.slice(defStart, styles.indexOf("\n}", defStart));
    const k9sVars = new Map<string, string>();
    for (const [k, v] of decls(defBody)) if (k !== "color-scheme") k9sVars.set(k, lightDarkDark(v));
    darkPalettes.set("k9s", k9sVars);
    for (const m of themesCss.matchAll(/\[data-theme="([\w-]+)"\] \{([^}]*)\}/g)) {
      const d = decls(m[2]!);
      if (d.find(([k]) => k === "color-scheme")?.[1] === "dark") {
        darkPalettes.set(m[1]!, new Map(d.filter(([k]) => k !== "color-scheme")));
      }
    }
    const resolveVar = (vars: Map<string, string>, name: string): string => {
      const v = vars.get(name)!;
      const ref = v.match(/^var\((--[\w-]+)\)$/);
      return ref ? resolveVar(vars, ref[1]!) : v;
    };
    const lum = (hex: string) => {
      const [r, g, b] = [0, 2, 4].map((i) => {
        const s = parseInt(hex.slice(1 + i, 3 + i), 16) / 255;
        return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
      });
      return 0.2126 * r! + 0.7152 * g! + 0.0722 * b!;
    };
    const contrast = (fg: string, bg: string) => {
      const [hi, lo] = [lum(fg), lum(bg)].sort((a, b) => b - a);
      return (hi! + 0.05) / (lo! + 0.05);
    };

    expect(darkPalettes.size).toBeGreaterThanOrEqual(30);
    for (const [id, vars] of darkPalettes) {
      colors["--term-bg"] = resolveVar(vars, "--term-bg");
      colors["--term-blue"] = resolveVar(vars, "--term-blue");
      colors["--term-bright-blue"] = resolveVar(vars, "--term-bright-blue");
      const theme = termTheme();
      expect(contrast(theme.blue!, theme.background!), `${id} blue`).toBeGreaterThanOrEqual(4.5);
      expect(contrast(theme.brightBlue!, theme.background!), `${id} brightBlue`).toBeGreaterThanOrEqual(4.5);
      expect(contrast(theme.blue!, theme.background!), `${id} blue readability`).toBeGreaterThanOrEqual(5.5);
      expect(contrast(theme.brightBlue!, theme.background!), `${id} brightBlue readability`).toBeGreaterThanOrEqual(5.5);
    }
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
    expect(ghostEl.textContent).toBe("c"); // one step: up to the next "/"
    expect(ghostEl.style.left).toBe("210px"); // 21 * (800/80)
    expect(ghostEl.style.top).toBe("0px");

    // Tab accepts the remaining characters and prevents focus movement
    const pd = vi.fn();
    expect(handle.handleKey({ key: "Tab", type: "keydown", ctrlKey: false, altKey: false, metaKey: false, shiftKey: false, preventDefault: pd } as any)).toBe(false);
    expect(pd).toHaveBeenCalledTimes(1);
    expect(sendData).toHaveBeenCalledWith("c");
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
    expect(ghostEl.textContent).toBe("t"); // from history, one word at a time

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

describe("createTerm: suggestion edges", () => {
  const press = (key: string, type = "keydown", o: Record<string, unknown> = {}) => ({ key, type, ctrlKey: false, altKey: false, metaKey: false, shiftKey: false, preventDefault: vi.fn(), ...o }) as any;

  function setup(o: { ghost?: any; screen?: any; createElement?: boolean } = {}) {
    const ghost = o.ghost ?? makeMockGhostEl();
    const screen = o.screen === undefined ? { clientWidth: 800, clientHeight: 240, appendChild: vi.fn() } : o.screen;
    vi.stubGlobal("document", { body: {}, ...(o.createElement === false ? {} : { createElement: (t: string) => (t === "span" && !made ? ((made = true), ghost) : { style: {} }) }) });
    let made = false;
    h.openSpy.mockImplementationOnce(() => {
      h.lastTermInstance!.element = screen === null ? undefined : { querySelector: () => screen };
    });
    const sendData = vi.fn();
    const handle = createTerm({} as HTMLElement, { context: "node", targetKey: "k", sendData });
    const inst = h.lastTermInstance!;
    const type = (line: string, typed: string) => {
      inst.lineText = line;
      inst.buffer.active.cursorX = line.length;
      inst.dataCb!(typed);
      inst.writeParsedCb!();
    };
    return { handle, inst, ghost, screen, sendData, type };
  }

  it("draws one cell-wide box per character where the element can hold children", () => {
    const ghost = Object.assign(makeMockGhostEl(), { replaceChildren: vi.fn() });
    const t = setup({ ghost });
    delete t.inst.options.fontFamily;
    delete t.inst.options.fontSize;
    t.type("# chroot", "chroot");
    const boxes = ghost.replaceChildren.mock.lastCall! as { textContent: string; style: Record<string, string> }[];
    expect(boxes.map((b) => b.textContent).join("")).toBe(" /host");
    expect(boxes[0]!.style.width).toBe("10px");
    expect(ghost.style).toMatchObject({ fontFamily: "monospace", fontSize: "13px", display: "block" });
    // Typing on along the suggestion keeps it; the echo then shortens it.
    const n = ghost.replaceChildren.mock.calls.length;
    t.inst.dataCb!(" ");
    expect(ghost.replaceChildren).toHaveBeenCalledTimes(n);
    t.inst.binaryCb!("x");
    expect(ghost.style.display).toBe("none");
    t.inst.cursorMoveCb!();
    t.inst.scrollCb!();
    t.inst.resizeCb!();
    expect(ghost.style.display).toBe("none");
  });

  it("hides the ghost while the screen has no size or input is off", () => {
    const t = setup({ screen: { clientWidth: 0, clientHeight: 0, appendChild: vi.fn() } });
    t.type("# chroot", "chroot");
    expect(t.ghost.style.display).toBe("none");
    t.screen.clientWidth = 800;
    t.screen.clientHeight = 240;
    t.inst.options.disableStdin = true;
    t.inst.writeParsedCb!();
    expect(t.ghost.style.display).toBe("none");
  });

  it("still takes a suggestion with Tab or the arrow without a place to draw it", () => {
    for (const o of [{ screen: null }, { createElement: false }]) {
      clearShellHistory();
      const t = setup(o);
      t.type("# chroot", "chroot");
      // Shift-Tab goes to the shell; the keyup of the arrow is swallowed, a later keypress is not.
      const shiftTab = press("Tab", "keydown", { shiftKey: true });
      expect(t.handle.handleKey(shiftTab)).toBe(true);
      expect(shiftTab.preventDefault).toHaveBeenCalled();
      const keypress = press("ArrowRight", "keypress");
      expect(t.handle.handleKey(keypress)).toBe(false);
      expect(t.sendData).not.toHaveBeenCalled();
      expect(t.handle.handleKey(press("ArrowRight"))).toBe(false);
      expect(t.sendData).toHaveBeenCalledWith(" /host");
      expect(t.handle.handleKey(press("ArrowRight", "keypress"))).toBe(false);
      expect(t.handle.handleKey(press("ArrowRight", "keyup"))).toBe(false);
      expect(t.handle.handleKey(press("a"))).toBe(true);
      expect(t.handle.handleKey(press("Tab", "keydown", { ctrlKey: true }))).toBe(true);
    }
  });

  it("swallows the keypress of a held suggestion key", () => {
    const t = setup();
    t.type("# chroot", "chroot");
    expect(t.handle.handleKey(press("ArrowRight", "keypress"))).toBe(false);
    expect(t.handle.handleKey(press("Escape", "keypress"))).toBe(false);
    expect(t.handle.handleKey(press("Escape", "keyup"))).toBe(false);
    expect(t.sendData).not.toHaveBeenCalled();
  });

  it("waits while output prints, for text as for bytes, and keeps quiet without a typed line", () => {
    const t = setup();
    t.handle.write("plain\n");
    expect(t.ghost.style.display).not.toBe("block");
    t.type("# chroot", "chroot");
    t.handle.write("x".repeat(40));
    expect(t.ghost.style.display).toBe("none");
    t.handle.write("y");
    vi.advanceTimersByTime(200);
    expect(t.ghost.style.display).toBe("block");
    t.handle.write(new Uint8Array([1]));
    expect(t.ghost.style.display).toBe("block");
  });

  it("a plain terminal passes every key through", () => {
    const handle = createTerm({} as HTMLElement);
    expect(handle.handleKey(press("Tab"))).toBe(true);
    handle.write("x\n");
    expect(h.writeSpy).toHaveBeenCalledWith("x\n");
  });
});
