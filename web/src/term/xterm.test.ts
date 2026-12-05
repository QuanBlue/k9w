import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const fitSpy = vi.fn();
const loadAddonSpy = vi.fn();
const openSpy = vi.fn();
const disposeSpy = vi.fn();
let lastTermOpts: Record<string, unknown> | undefined;
let lastTermInstance: { options: Record<string, unknown>; loadAddon: typeof loadAddonSpy; open: typeof openSpy; dispose: typeof disposeSpy } | undefined;

vi.mock("@xterm/xterm", () => ({
  Terminal: class MockTerminal {
    options: Record<string, unknown>;
    loadAddon = loadAddonSpy;
    open = openSpy;
    dispose = disposeSpy;
    constructor(opts: Record<string, unknown>) {
      this.options = { ...opts };
      lastTermOpts = opts;
      lastTermInstance = this;
    }
  },
}));

vi.mock("@xterm/addon-fit", () => ({
  FitAddon: class MockFitAddon {
    fit = fitSpy;
  },
}));

vi.mock("@xterm/xterm/css/xterm.css", () => ({}));

const colors: Record<string, string> = {};
vi.mock("../theme", () => ({
  cssColor: (name: string) => colors[name] ?? `var(${name})`,
}));

import { createTerm, termTheme } from "./xterm";

beforeEach(() => {
  fitSpy.mockReset();
  loadAddonSpy.mockReset();
  openSpy.mockReset();
  disposeSpy.mockReset();
  lastTermOpts = undefined;
  lastTermInstance = undefined;
  for (const k of Object.keys(colors)) delete colors[k];
  vi.stubGlobal("document", { body: {} });
  vi.stubGlobal("getComputedStyle", () => ({ fontFamily: "JetBrains Mono" }));
});

afterEach(() => vi.unstubAllGlobals());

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

    expect(lastTermOpts?.fontFamily).toBe("JetBrains Mono");
    expect(lastTermOpts?.fontSize).toBe(13);
    expect(lastTermOpts?.scrollback).toBe(2000);
    expect(loadAddonSpy).toHaveBeenCalledTimes(1);
    expect(openSpy).toHaveBeenCalledWith(el);

    handle.fit();
    expect(fitSpy).toHaveBeenCalledTimes(1);

    // fit swallows layout errors when element is not laid out yet
    fitSpy.mockImplementationOnce(() => {
      throw new Error("not laid out");
    });
    expect(() => handle.fit()).not.toThrow();

    colors["--term-bg"] = "#000000";
    handle.retheme();
    expect((lastTermInstance!.options.theme as { background: string }).background).toBe("#000000");

    handle.dispose();
    expect(disposeSpy).toHaveBeenCalledTimes(1);
  });
});
