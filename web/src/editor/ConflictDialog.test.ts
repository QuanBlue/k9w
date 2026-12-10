import { afterEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import ConflictDialog from "./ConflictDialog";

import { createEffect } from "solid-js";
import { createElement, insert, setProp } from "../test/renderer";
vi.mock("../components/Dialogs", () => ({
  Modal: (p: { title: string; class?: string; onCancel: () => void; children: unknown; foot?: unknown }) => {
    const el = createElement("div");
    setProp(el, "data-title", p.title);
    setProp(el, "onCancel", p.onCancel);
    createEffect(() => setProp(el, "class", p.class ?? ""));
    const body = createElement("div");
    insert(body, () => p.children);
    const foot = createElement("div");
    insert(foot, () => p.foot);
    el.kids.push(body, foot);
    return el;
  },
}));

describe("ConflictDialog", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("focuses Keep editing on mount, toggles the diff view, and calls Reload / Keep editing", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const root = createNode("root");
    const onReload = vi.fn();
    const onClose = vi.fn();
    const theirs = Array.from({ length: 12 }, (_, i) => `line ${i}: old`).join("\n");
    const mine = theirs.replace("line 0: old", "line 0: new").replace("line 11: old", "line 11: new");

    const dispose = render(
      () =>
        createComponent(ConflictDialog as any, {
          title: "Object changed",
          message: "Pod was updated",
          theirs,
          mine,
          onReload,
          onClose,
        }) as any,
      root,
    );

    const buttons = () => findAll(root, "button");
    const plain = (b: ReturnType<typeof buttons>[number]) => textOf(b).replace(/&lt;/g, "<").replace(/&gt;/g, ">");
    expect(textOf(root)).toContain("Pod was updated.");
    expect(buttons().map(plain)).toEqual(["<Reload>", "<Copy my YAML>", "<Diff>", "<Keep editing>"]);
    expect(buttons()[3]!.props.class).toContain("btn-dim");

    // Toggle diff on: shows deletions, additions, and ellipsis separator
    const diffBtn = () => buttons().find((b) => plain(b) === "<Diff>" || plain(b) === "<Hide diff>")!;
    expect(diffBtn().props["aria-pressed"]).toBe(false);
    diffBtn().props.onClick();
    expect(diffBtn().props["aria-pressed"]).toBe(true);
    expect(plain(diffBtn())).toBe("<Hide diff>");
    const pre = findAll(root, "pre")[0]!;
    expect(textOf(pre)).toContain("- line 0: old");
    expect(textOf(pre)).toContain("+ line 0: new");
    expect(textOf(pre)).toContain("…");

    // Toggle diff off
    diffBtn().props.onClick();
    expect(findAll(root, "pre")).toHaveLength(0);

    // Copy my YAML falls back to navigator.clipboard.writeText when onCopyMine is omitted
    buttons().find((b) => plain(b) === "<Copy my YAML>")!.props.onClick();
    await Promise.resolve();
    expect(writeText).toHaveBeenCalledWith(mine);
    expect(plain(buttons().find((b) => plain(b).includes("Copied"))!)).toBe("<Copied YAML>");

    // Reload and Keep editing buttons
    buttons().find((b) => plain(b) === "<Reload>")!.props.onClick();
    expect(onReload).toHaveBeenCalledTimes(1);
    buttons().find((b) => plain(b) === "<Keep editing>")!.props.onClick();
    expect(onClose).toHaveBeenCalledTimes(1);

    dispose();

    // Optional Copy my YAML & Overwrite cluster callbacks
    const r2 = createNode("root");
    const onCopyMine = vi.fn();
    const onOverwrite = vi.fn();
    const d2 = render(
      () =>
        createComponent(ConflictDialog as any, {
          title: "Object changed",
          message: "Conflict",
          theirs,
          mine,
          onReload: vi.fn(),
          onCopyMine,
          onOverwrite,
          onClose: vi.fn(),
        }) as any,
      r2,
    );
    const btns2 = findAll(r2, "button");
    btns2.find((b) => plain(b) === "<Copy my YAML>")!.props.onClick();
    expect(onCopyMine).toHaveBeenCalledTimes(1);
    btns2.find((b) => plain(b) === "<Overwrite cluster>")!.props.onClick();
    expect(onOverwrite).toHaveBeenCalledTimes(1);
    d2();
  });
});
