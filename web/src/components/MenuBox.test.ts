import { afterEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render } from "../test/renderer";
import { MenuBox } from "./MenuBox";

afterEach(() => vi.unstubAllGlobals());

describe("MenuBox and the Tab key", () => {
  it("traps Tab only when it is a dialog", () => {
    vi.stubGlobal("document", { activeElement: null });
    for (const modal of [false, true]) {
      const root = createNode("root");
      const dispose = render(() => createComponent(MenuBox as any, { title: "Models", modal, onClose: () => {}, children: null }) as never, root);
      const backdrop = findAll(root, "div").find((d) => String(d.props.class).includes("menu-backdrop"))!;
      // The renderer has no DOM queries: the box has nothing to focus inside it.
      (backdrop as unknown as { querySelectorAll: () => unknown[] }).querySelectorAll = () => [];
      const e = { key: "Tab", preventDefault: vi.fn(), stopPropagation: vi.fn() };
      backdrop.props.onKeyDown(e);
      expect(e.preventDefault).toHaveBeenCalledTimes(modal ? 1 : 0);
      dispose();
    }
  });
});
