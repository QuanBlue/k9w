import { describe, expect, it, vi } from "vitest";
import { createComponent, createElement, createNode, findAll, insert, render, textOf } from "../test/renderer";

vi.mock("solid-js/web", () => ({
  Dynamic: (props: any) => {
    const el = createElement(props.component);
    el.props.class = props.class;
    insert(el, () => props.children);
    return el;
  },
}));

import { Markdown } from "./Markdown";

describe("Markdown view", () => {
  it("renders headings, paragraphs, inline styles, links, code, hr, lists, task lists, blockquotes, tables, and callout", () => {
    const md = [
      "# Main Heading",
      "",
      "Intro with `code`, **bold**, **bold with `ic`**, *em*, ~~del~~, <u>under</u>, and [docs](https://example.com).",
      "",
      "---",
      "",
      "- [x] done task",
      "- [ ] todo task",
      "  ```yaml",
      "  kind: Pod",
      "  ```",
      "",
      "2. ordered item",
      "",
      "> quoted text",
      "",
      "| Name | Status | Count | Extra |",
      "| :--- | :---: | ---: | --- |",
      "| web-1 | Running | 3 | ok |",
      "",
      "```",
      "plain code",
      "```",
      "",
      "Should I restart it?",
    ].join("\n");

    const root = createNode("root");
    const dispose = render(() => createComponent(Markdown as any, { text: md, callout: true }) as any, root);

    const out = textOf(root);
    expect(out).toContain("Main Heading");
    expect(out).toContain("docs (https://example.com)");
    expect(out).toContain("done task");
    expect(out).toContain("todo task");
    expect(out).toContain("ordered item");
    expect(out).toContain("quoted text");
    expect(out).toContain("web-1");
    expect(out).toContain("Running");
    expect(out).toContain("plain code");
    expect(out).toContain("Should I restart it?");

    expect(findAll(root, "hr")).toHaveLength(1);
    expect(findAll(root, "blockquote")).toHaveLength(1);
    expect(findAll(root, "table")).toHaveLength(1);
    expect(findAll(root, "ol")[0]!.props.start).toBe(2);
    expect(findAll(root, "input")).toHaveLength(2);
    expect(findAll(root, "input")[0]!.props.checked).toBe(true);
    expect(findAll(root, "input")[1]!.props.checked).toBe(false);
    expect(findAll(root, "em").length).toBeGreaterThan(0);
    expect(findAll(root, "del").length).toBeGreaterThan(0);
    expect(findAll(root, "u").length).toBeGreaterThan(0);
    expect(findAll(root, "strong").length).toBeGreaterThan(0);
    expect(findAll(root, "div").some((d) => d.props.class === "ai-ask")).toBe(true);
    dispose();
  });

  it("renders partial table (header only) and non-callout mode", () => {
    const root = createNode("root");
    const dispose = render(() => createComponent(Markdown as any, { text: "| A | B |\n| -", callout: false }) as any, root);
    const tbl = findAll(root, "table")[0]!;
    expect(tbl.props.classList).toEqual({ "ai-table-partial": true });
    expect(findAll(root, "tbody")).toHaveLength(0);
    dispose();
  });

  it("copies a code block with its button", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const root = createNode("root");
    const dispose = render(() => createComponent(Markdown as any, { text: "```bash\nkubectl get pods\nkubectl get ns\n```" }) as any, root);

    const button = findAll(root, "button")[0]!;
    expect(textOf(button)).toContain("copy");
    vi.useFakeTimers();
    button.props.onClick();
    await vi.advanceTimersByTimeAsync(0);
    expect(textOf(button)).toContain("copied");
    expect(writeText).toHaveBeenCalledWith("kubectl get pods\nkubectl get ns");
    // The answer on the button goes back to "copy" after a moment.
    await vi.advanceTimersByTimeAsync(1500);
    expect(textOf(button)).not.toContain("copied");
    expect(textOf(button)).toContain("copy");

    dispose();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });
});

describe("Markdown view: a copy the browser refuses", () => {
  it("says failed on the button", async () => {
    vi.stubGlobal("navigator", { clipboard: { writeText: vi.fn().mockRejectedValue(new Error("denied")) } });
    vi.stubGlobal("document", { createElement: () => ({ style: {}, select() {}, remove() {} }), body: { appendChild() {} }, execCommand: () => false });
    vi.useFakeTimers();
    const root = createNode("root");
    const dispose = render(() => createComponent(Markdown as any, { text: "```\nls\n```" }) as any, root);
    const button = findAll(root, "button")[0]!;
    button.props.onClick();
    await vi.advanceTimersByTimeAsync(0);
    expect(textOf(button)).toContain("failed");
    dispose();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });
});
