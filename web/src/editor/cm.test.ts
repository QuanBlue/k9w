import { beforeEach, describe, expect, it, vi } from "vitest";

const hoisted = vi.hoisted(() => {
  const exHandlers = new Map<string, (cm: { cm6: unknown }) => void>();
  const state = {
    modeCb: undefined as ((e: { mode: string; subMode?: string }) => void) | undefined,
    modSRun: undefined as (() => boolean) | undefined,
    updateCb: undefined as ((u: { docChanged: boolean }) => void) | undefined,
    lastView: undefined as MockEditorView | undefined,
    cmEnabled: true,
  };

  class MockEditorView {
    state: { doc: { toString: () => string } };
    dispatches: unknown[] = [];
    focus = vi.fn();
    destroy = vi.fn();
    private docText: string;

    constructor(opts: { parent: HTMLElement; state: { doc: string } }) {
      this.docText = opts.state.doc;
      this.state = { doc: { toString: () => this.docText } };
      state.lastView = this;
    }

    dispatch(tr: { changes?: { from: number; to: number; insert: string }; effects?: unknown }) {
      this.dispatches.push(tr);
      if (tr.changes) {
        const { from, to, insert } = tr.changes;
        this.docText = this.docText.slice(0, from) + insert + this.docText.slice(to);
      }
    }

    static theme = vi.fn((spec: unknown) => ({ theme: spec }));
    static lineWrapping = { ext: "lineWrapping" };
    static contentAttributes = { of: vi.fn((attrs: unknown) => ({ attrs })) };
    static updateListener = {
      of: vi.fn((fn: (u: { docChanged: boolean }) => void) => {
        state.updateCb = fn;
        return { update: fn };
      }),
    };
  }

  return { exHandlers, state, MockEditorView };
});

vi.mock("@codemirror/view", () => ({
  EditorView: hoisted.MockEditorView,
  drawSelection: vi.fn(() => ({})),
  highlightActiveLineGutter: vi.fn(() => ({})),
  highlightSpecialChars: vi.fn(() => ({})),
  keymap: {
    of: vi.fn((bindings: Array<{ key?: string; run?: () => boolean }>) => {
      for (const b of bindings) if (b.key === "Mod-s" && b.run) hoisted.state.modSRun = b.run;
      return { bindings };
    }),
  },
  lineNumbers: vi.fn(() => ({})),
}));

vi.mock("@codemirror/state", () => ({
  Compartment: class {
    of = vi.fn((ext: unknown) => ({ compartment: ext }));
    reconfigure = vi.fn((ext: unknown) => ({ reconfigure: ext }));
  },
  EditorState: {
    create: vi.fn((cfg: { doc: string; extensions: unknown[] }) => cfg),
    tabSize: { of: vi.fn((n: number) => ({ tabSize: n })) },
  },
  Prec: {
    highest: vi.fn((x: unknown) => x),
    high: vi.fn((x: unknown) => x),
  },
}));

vi.mock("@codemirror/language", () => ({
  bracketMatching: vi.fn(() => ({})),
  HighlightStyle: { define: vi.fn((s: unknown) => s) },
  indentOnInput: vi.fn(() => ({})),
  indentUnit: { of: vi.fn(() => ({})) },
  syntaxHighlighting: vi.fn(() => ({})),
}));

vi.mock("@codemirror/commands", () => ({
  defaultKeymap: [],
  history: vi.fn(() => ({})),
  historyKeymap: [],
  indentWithTab: {},
}));

vi.mock("@codemirror/lang-yaml", () => ({
  yaml: vi.fn(() => ({})),
}));

vi.mock("@replit/codemirror-vim", () => ({
  Vim: {
    defineEx: vi.fn((name: string, _short: string, fn: (cm: { cm6: unknown }) => void) => {
      hoisted.exHandlers.set(name, fn);
    }),
  },
  vim: vi.fn(() => ({})),
  getCM: vi.fn(() =>
    hoisted.state.cmEnabled
      ? {
          on: (_ev: string, fn: (e: { mode: string; subMode?: string }) => void) => {
            hoisted.state.modeCb = fn;
          },
        }
      : null,
  ),
}));

import { createEditor } from "./cm";

beforeEach(() => {
  hoisted.state.modeCb = undefined;
  hoisted.state.modSRun = undefined;
  hoisted.state.updateCb = undefined;
  hoisted.state.lastView = undefined;
  hoisted.state.cmEnabled = true;
});

describe("createEditor", () => {
  it("wires CodeMirror, vim ex commands, Mod-s, mode updates, minimal setValue, focus, and destroy", () => {
    const hooks = {
      onSave: vi.fn(),
      onChange: vi.fn(),
      onWrite: vi.fn(),
      onQuit: vi.fn(),
      onWriteQuit: vi.fn(),
      onMode: vi.fn(),
    };
    const ed = createEditor({} as HTMLElement, "kind: Pod\nname: old\n", hooks);

    expect(hooks.onMode).toHaveBeenCalledWith("-- NORMAL --");
    expect(ed.value()).toBe("kind: Pod\nname: old\n");

    // Mod-s triggers onSave
    expect(hoisted.state.modSRun?.()).toBe(true);
    expect(hooks.onSave).toHaveBeenCalledTimes(1);

    // Update listener triggers onChange only when docChanged is true
    hoisted.state.updateCb?.({ docChanged: false });
    expect(hooks.onChange).not.toHaveBeenCalled();
    hoisted.state.updateCb?.({ docChanged: true });
    expect(hooks.onChange).toHaveBeenCalledTimes(1);

    // Vim mode changes forward to onMode
    hoisted.state.modeCb?.({ mode: "insert" });
    expect(hooks.onMode).toHaveBeenLastCalledWith("-- INSERT --");

    // Vim ex commands dispatch to this editor's hooks, and ignore unknown views
    hoisted.exHandlers.get("write")!({ cm6: hoisted.state.lastView });
    hoisted.exHandlers.get("quit")!({ cm6: hoisted.state.lastView });
    hoisted.exHandlers.get("wq")!({ cm6: hoisted.state.lastView });
    hoisted.exHandlers.get("xit")!({ cm6: hoisted.state.lastView });
    hoisted.exHandlers.get("write")!({ cm6: {} });
    expect(hooks.onWrite).toHaveBeenCalledTimes(1);
    expect(hooks.onQuit).toHaveBeenCalledTimes(1);
    expect(hooks.onWriteQuit).toHaveBeenCalledTimes(2);

    // setValue dispatches only the changed middle slice
    ed.setValue("kind: Pod\nname: new\n");
    expect(ed.value()).toBe("kind: Pod\nname: new\n");
    expect(hoisted.state.lastView!.dispatches.at(-1)).toEqual({
      changes: { from: 16, to: 19, insert: "new" },
    });

    ed.focus();
    expect(hoisted.state.lastView!.focus).toHaveBeenCalledTimes(1);
    ed.setVim(false);
    expect(hooks.onMode).toHaveBeenLastCalledWith("");
    ed.setVim(true);
    expect(hooks.onMode).toHaveBeenLastCalledWith("-- NORMAL --");
    ed.destroy();
    expect(hoisted.state.lastView!.destroy).toHaveBeenCalledTimes(1);
  });

  it("reuses ex definitions on second editor and handles missing CM handle", () => {
    hoisted.state.cmEnabled = false;
    const hooks = {
      onSave: vi.fn(),
      onChange: vi.fn(),
      onWrite: vi.fn(),
      onQuit: vi.fn(),
      onWriteQuit: vi.fn(),
      onMode: vi.fn(),
    };
    const ed = createEditor({} as HTMLElement, "a", hooks);
    expect(ed.value()).toBe("a");
    expect(hooks.onMode).toHaveBeenCalledWith("-- NORMAL --");

    const hooksNoVim = {
      onSave: vi.fn(),
      onChange: vi.fn(),
      onWrite: vi.fn(),
      onQuit: vi.fn(),
      onWriteQuit: vi.fn(),
      onMode: vi.fn(),
    };
    const edNoVim = createEditor({} as HTMLElement, "b", hooksNoVim, { vim: false });
    expect(edNoVim.value()).toBe("b");
    expect(hooksNoVim.onMode).toHaveBeenCalledWith("");
  });
});
