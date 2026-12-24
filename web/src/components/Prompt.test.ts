import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Node as BaseNode } from "../test/renderer";

interface InputNode extends BaseNode {
  value: string;
  selectionStart: number;
  isConnected: boolean;
  setSelectionRange: ReturnType<typeof vi.fn>;
}

vi.mock("../test/renderer", async (orig) => {
  const mod = await orig<typeof import("../test/renderer")>();
  return {
    ...mod,
    createElement: (tag: string) => {
      const n = mod.createElement(tag) as InputNode;
      n.value = "";
      n.selectionStart = 0;
      n.isConnected = true;
      n.setSelectionRange = vi.fn();
      return n;
    },
    setProp: (n: BaseNode, k: string, v: unknown, prev?: unknown) => {
      if (k === "value") (n as InputNode).value = String(v ?? "");
      return mod.setProp(n, k, v, prev);
    },
  };
});

import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { Prompt } from "./Prompt";

let activeEl: unknown = null;

beforeEach(() => {
  activeEl = null;
  vi.stubGlobal("document", {
    get activeElement() {
      return activeEl;
    },
  });
});

afterEach(() => vi.unstubAllGlobals());

describe("Prompt", () => {
  it("supports command mode, suggestions, cycling, Tab/ArrowRight accept, Enter, Escape, and blur leave", () => {
    const root = createNode("root");
    const onInput = vi.fn();
    const onSubmit = vi.fn();
    const onCancel = vi.fn();
    const onLeave = vi.fn();

    const dispose = render(
      () =>
        createComponent(Prompt as any, {
          kind: ":",
          initial: "po",
          suggest: (v: string) => (v === "po" ? ["pods", "podtemplates"] : v === "nomatch" ? ["other"] : []),
          onInput,
          onSubmit,
          onCancel,
          onLeave,
        }) as any,
      root,
    );

    const input = findAll(root, "input")[0] as InputNode;
    expect(input.props["aria-label"]).toBe("Command");
    expect(input.props["aria-describedby"]).toBe("prompt-suggest");
    expect(input.setSelectionRange).toHaveBeenCalledWith(2, 2);
    expect(textOf(root)).toContain("suggestion pods, Tab to accept");
    expect(textOf(root)).toContain("Tab accept · ↑/↓ 1/2");

    // Cycle suggestions with ArrowDown / ArrowUp
    input.selectionStart = 2;
    const eDown = { key: "ArrowDown", preventDefault: vi.fn(), currentTarget: input };
    input.props.onKeyDown(eDown);
    expect(eDown.preventDefault).toHaveBeenCalled();
    expect(textOf(root)).toContain("suggestion podtemplates");
    expect(textOf(root)).toContain("Tab accept · ↑/↓ 2/2");

    const eUp = { key: "ArrowUp", preventDefault: vi.fn(), currentTarget: input };
    input.props.onKeyDown(eUp);
    expect(textOf(root)).toContain("suggestion pods");

    // Accept suggestion with ArrowRight at end
    const eRight = { key: "ArrowRight", preventDefault: vi.fn(), currentTarget: input };
    input.props.onKeyDown(eRight);
    expect(eRight.preventDefault).toHaveBeenCalled();
    expect(input.value).toBe("pods");
    expect(onInput).toHaveBeenCalledWith("pods");

    // Type text with non-matching suggestion -> empty ghost, no dangling aria-describedby; Tab still preventsDefault
    input.value = "nomatch";
    input.props.onInput({ currentTarget: input });
    expect(textOf(root)).not.toContain("Tab to accept");
    expect(input.props["aria-describedby"]).toBeUndefined();
    const eTab = { key: "Tab", preventDefault: vi.fn(), currentTarget: input };
    input.props.onKeyDown(eTab);
    expect(eTab.preventDefault).toHaveBeenCalled();

    // Enter submits, Escape cancels
    const eEnter = { key: "Enter", preventDefault: vi.fn(), currentTarget: input };
    input.props.onKeyDown(eEnter);
    expect(onSubmit).toHaveBeenCalledWith("nomatch");

    const eEsc = { key: "Escape", preventDefault: vi.fn(), currentTarget: input };
    input.props.onKeyDown(eEsc);
    expect(onCancel).toHaveBeenCalledTimes(1);

    // Other keys (e.g. "x") are ignored without preventDefault
    const eOther = { key: "x", preventDefault: vi.fn(), currentTarget: input };
    input.props.onKeyDown(eOther);
    expect(eOther.preventDefault).not.toHaveBeenCalled();

    // Blur: when activeElement === input (window blur), does not call onLeave; otherwise calls onLeave
    activeEl = input;
    input.props.onBlur();
    expect(onLeave).not.toHaveBeenCalled();
    activeEl = null;
    input.props.onBlur();
    expect(onLeave).toHaveBeenCalledWith("nomatch");

    dispose();
  });

  it("supports filter mode without suggest and with custom label", () => {
    const root = createNode("root");
    const dispose = render(
      () =>
        createComponent(Prompt as any, {
          kind: "/",
          initial: "",
          onSubmit: () => {},
          onCancel: () => {},
        }) as any,
      root,
    );
    const input = findAll(root, "input")[0] as InputNode;
    expect(input.props["aria-label"]).toBe("Filter");
    expect(input.props["aria-describedby"]).toBeUndefined();
    expect(textOf(root)).toContain("/");
    dispose();

    // Empty command prompt shows idle completion hint
    const cmdRoot = createNode("root");
    const disposeCmd = render(
      () =>
        createComponent(Prompt as any, {
          kind: ":",
          initial: "",
          onSubmit: () => {},
          onCancel: () => {},
        }) as any,
      cmdRoot,
    );
    expect(textOf(cmdRoot)).toContain("Tab completes");
    disposeCmd();
  });
});

describe("Prompt with one suggestion", () => {
  it("offers Tab only, without the cycling keys", () => {
    const root = createNode("root");
    const noop = () => {};
    const dispose = render(
      () => createComponent(Prompt as any, { kind: ":", initial: "po", suggest: () => ["pods"], onInput: noop, onSubmit: noop, onCancel: noop, onLeave: noop }) as any,
      root,
    );
    expect(textOf(root)).toContain("Tab accept");
    expect(textOf(root)).not.toContain("↑/↓");
    dispose();
  });
});
