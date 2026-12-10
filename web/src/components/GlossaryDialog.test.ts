import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { GPage } from "../glossary";
import { createComponent, createNode, findAll, render, textOf, type Node } from "../test/renderer";
import { columnUnderMouse, GlossaryColumns, GlossaryDialog, toneClass, ValueChip } from "./GlossaryDialog";

const modal = vi.hoisted(() => ({ props: null as any }));

vi.mock("./Dialogs", () => ({
  Modal: (p: any) => {
    modal.props = p;
    void p.title;
    void p.class;
    return [p.children, p.foot];
  },
}));
vi.mock("./MenuBox", () => ({ Hints: (p: any) => p.items.map((i: string[]) => i.join(" ")).join(" | ") }));

class FakeInput {}

beforeEach(() => {
  modal.props = null;
  vi.stubGlobal("HTMLInputElement", FakeInput);
});
afterEach(() => vi.unstubAllGlobals());

const PAGES: GPage[] = [
  { title: "Overview", lead: "Each group of columns.", terms: [["Connection", "reach and sign-in"]] },
  {
    title: "Connection",
    columns: [
      {
        name: "STATUS",
        line: "Can k9w reach it",
        values: [
          { label: "Remote rows", values: [{ v: "ok", tone: "ok", means: "reached", todo: "nothing" }] },
          { values: [{ v: "unreachable", tone: "err", means: "no answer" }] },
        ],
      },
      { name: "SERVER", line: "The API address" },
    ],
  },
  { title: "Terms", terms: [["ceiling", "the most a group may get"], ["primary", "the cluster k9w runs in"]] },
];

function mount(start?: number) {
  const onClose = vi.fn();
  const root = createNode("root");
  const dispose = render(() => createComponent(GlossaryDialog as any, { title: "Clusters: columns and terms", pages: PAGES, start, onClose }) as any, root);
  const form = findAll(root, "div").find((n) => String(n.props.class).includes("role-form"))!;
  const body = () => findAll(root, "div").find((n) => String(n.props.class).includes("gl-body"))!;
  const tabs = () => findAll(root, "button").filter((b) => b.props.type === "button" && /^\d /.test(textOf(b)));
  const filter = () => findAll(root, "input").find((n) => n.props["aria-label"] === "Filter the glossary");
  return { root, form, body, tabs, filter, onClose, dispose };
}

const press = (n: Node, key: string, extra: Record<string, unknown> = {}) => {
  const e = { key, ctrlKey: false, metaKey: false, altKey: false, target: null, currentTarget: undefined, preventDefault: vi.fn(), stopPropagation: vi.fn(), ...extra };
  n.props.onKeyDown(e);
  return e;
};

describe("GlossaryDialog helpers", () => {
  it("draws a value as a chip in the table's colour", () => {
    expect(toneClass("warn")).toBe("gl-chip gl-warn");
    const root = createNode("root");
    const dispose = render(() => createComponent(ValueChip as any, { v: "ok", tone: "ok" }) as any, root);
    const chip = findAll(root, "span")[0]!;
    expect(chip.props.class).toBe("gl-chip gl-ok");
    expect(textOf(chip)).toBe("ok");
    dispose();
  });

  it("passes extra attributes to each column section", () => {
    const root = createNode("root");
    const dispose = render(() => createComponent(GlossaryColumns as any, { columns: PAGES[1]!.columns, attrs: (i: number) => ({ "data-line": `c:${i}` }) }) as any, root);
    expect(findAll(root, "section").map((s) => s.props["data-line"])).toEqual(["c:0", "c:1"]);
    dispose();
  });

  it("finds the column header under the mouse", () => {
    const head = (first: string | null, text: string) => ({ firstChild: first === null ? null : { textContent: first }, textContent: text });
    const mk = (opts: { gridByClosest: boolean; heads: unknown[]; role?: string }) => {
      const grid = { querySelectorAll: () => opts.heads };
      const row: any = {
        closest: () => (opts.gridByClosest ? grid : null),
        parentElement: { parentElement: { parentElement: grid } },
      };
      const other = { getAttribute: () => "gridcell" };
      const cell: any = { getAttribute: () => opts.role ?? "gridcell", parentElement: row };
      row.children = [other, cell];
      const hovered = [{}, { closest: () => cell }];
      return { querySelectorAll: () => hovered } as unknown as Document;
    };
    expect(columnUnderMouse(mk({ gridByClosest: true, heads: [head("NAME", ""), head("CPU ↓", "")] }))).toBe("CPU");
    // No grid role: the grid is three parents up; no first child: the header's own text.
    expect(columnUnderMouse(mk({ gridByClosest: false, heads: [head(null, ""), head(null, " MEM↑ ")] }))).toBe("MEM");
    // No header at that index.
    expect(columnUnderMouse(mk({ gridByClosest: true, heads: [] }))).toBe("");
    // Nothing hovered, or a hovered element outside a table.
    expect(columnUnderMouse({ querySelectorAll: () => [] } as unknown as Document)).toBe("");
    expect(columnUnderMouse({ querySelectorAll: () => [{ closest: () => null }] } as unknown as Document)).toBe("");
    // A cell with no row, and a row with no grid anywhere.
    expect(columnUnderMouse({ querySelectorAll: () => [{ closest: () => ({ parentElement: null }) }] } as unknown as Document)).toBe("");
    const lone: any = { closest: () => null, parentElement: null, children: [] };
    expect(columnUnderMouse({ querySelectorAll: () => [{ closest: () => ({ parentElement: lone }) }] } as unknown as Document)).toBe("");
    // The default document.
    vi.stubGlobal("document", { querySelectorAll: () => [] });
    expect(columnUnderMouse()).toBe("");
  });
});

describe("GlossaryDialog", () => {
  it("opens on the start page (clamped), switches pages by number and tab, and closes", () => {
    const t = mount(9);
    expect(modal.props.title).toBe("Clusters: columns and terms");
    expect(modal.props.class).toBe("role-info dialog-glossary");
    expect(textOf(t.root)).toContain("1-3 page | / filter | tab next | ? keys | esc close");
    expect(t.body().props["aria-label"]).toBe("Terms");
    expect(textOf(t.body())).toContain("the most a group may get");
    expect(t.tabs().map((b) => b.props["aria-pressed"])).toEqual([false, false, true]);

    // Number keys; the focus follows to the tab.
    const focus = vi.fn();
    const e = press(t.form, "2", { currentTarget: { querySelectorAll: () => [{}, { focus }] } });
    expect(e.preventDefault).toHaveBeenCalled();
    expect(focus).toHaveBeenCalled();
    const b = textOf(t.body());
    expect(b).toContain("STATUS");
    expect(b).toContain("Can k9w reach it");
    expect(b).toContain("Remote rows:");
    expect(b).toContain("reachednothing");
    expect(b).toContain("unreachableno answer");
    expect(findAll(t.body(), "span").filter((s) => s.props.class === "gl-chip gl-err")).toHaveLength(1);

    // Out of range, not a number, modifiers, and keys typed in an input are left alone.
    for (const [k, extra] of [["0", {}], ["4", {}], ["x", {}], ["1", { ctrlKey: true }], ["1", { metaKey: true }], ["1", { altKey: true }], ["1", { target: new FakeInput() }]] as const) {
      expect(press(t.form, k, extra).preventDefault).not.toHaveBeenCalled();
    }
    expect(t.body().props["aria-label"]).toBe("Connection");

    t.tabs()[0]!.props.onClick();
    expect(textOf(t.body())).toContain("Each group of columns.");
    expect(textOf(t.body())).toContain("reach and sign-in");
    // A page change with no element to focus is fine.
    press(t.form, "3", { currentTarget: { querySelectorAll: () => [] } });
    expect(t.body().props["aria-label"]).toBe("Terms");

    findAll(t.root, "button").find((b) => textOf(b).includes("Close"))!.props.onClick();
    expect(t.onClose).toHaveBeenCalledTimes(1);
    expect(modal.props.onCancel).toBe(t.onClose);
    t.dispose();
  });

  it("filters across the pages with /, and Esc or Enter leave the filter", async () => {
    const t = mount();
    expect(t.body().props["aria-label"]).toBe("Overview");
    expect(t.filter()).toBeUndefined();
    const slash = press(t.form, "/");
    expect(slash.stopPropagation).toHaveBeenCalled();
    const input = t.filter()!;
    expect(input).toBeDefined();
    const focus = vi.spyOn(input, "focus");
    await Promise.resolve();
    expect(focus).toHaveBeenCalled();

    // Enter with an empty filter closes it.
    press(input, "Enter");
    expect(t.filter()).toBeUndefined();

    press(t.form, "/");
    t.filter()!.props.onInput({ currentTarget: { value: "reach" } });
    expect(t.body().props["aria-label"]).toBe("Matches");
    expect(t.tabs().every((b) => b.props["aria-pressed"] === false)).toBe(true);
    // The lead page's terms are not searched; the Connection column is.
    const m = textOf(t.body());
    expect(m).toContain("Connection");
    expect(m).toContain("STATUS");
    expect(m).not.toContain("reach and sign-in");
    expect(findAll(t.body(), "dl")).toHaveLength(0);

    t.filter()!.props.onInput({ currentTarget: { value: "ceiling" } });
    expect(findAll(t.body(), "h4").map(textOf)).toEqual(["Terms"]);
    expect(findAll(t.body(), "section")).toHaveLength(0);

    // Enter keeps the matches; other keys in the input do nothing.
    expect(press(t.filter()!, "a").preventDefault).not.toHaveBeenCalled();
    press(t.filter()!, "Enter");
    expect(t.filter()).toBeDefined();
    expect(textOf(t.body())).toContain("the most a group may get");

    t.filter()!.props.onInput({ currentTarget: { value: "zzz" } });
    expect(textOf(t.body())).toContain("Nothing matches “zzz”.");

    // A number key clears the filter and opens the page.
    press(t.form, "2");
    expect(t.body().props["aria-label"]).toBe("Connection");

    press(t.form, "/");
    t.filter()!.props.onInput({ currentTarget: { value: "api" } });
    press(t.filter()!, "Escape");
    expect(t.filter()).toBeUndefined();
    expect(t.body().props["aria-label"]).toBe("Connection");

    // A tab click clears the filter too.
    press(t.form, "/");
    t.filter()!.props.onInput({ currentTarget: { value: "api" } });
    t.tabs()[2]!.props.onClick();
    expect(t.body().props["aria-label"]).toBe("Terms");

    // Pressing '?' toggles the keyboard shortcuts modal and its close callback hides it.
    const qEv = press(t.form, "?");
    expect(qEv.preventDefault).toHaveBeenCalledTimes(1);
    expect(qEv.stopPropagation).toHaveBeenCalledTimes(1);
    expect(textOf(t.root)).toContain("KEYBOARD SHORTCUTS");
    expect(textOf(t.root)).toContain("Filter columns and terms");
    const closeKeys = findAll(t.root, "button").find((b) => b.props["aria-label"] === "Close keyboard shortcuts")!;
    closeKeys.props.onClick();
    expect(textOf(t.root)).not.toContain("KEYBOARD SHORTCUTS");
    t.dispose();
  });
});
