import { createRoot } from "solid-js";
import { describe, expect, it } from "vitest";
import { bindingFor, displayKey, type KeyCtx } from "../keys";
import type { Row, TableFrame } from "../ws/protocol";
import { createTableModel, type TableModel } from "./model";

const cols: TableFrame = { id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] };
const row = (n: string): Row => ({ uid: n, ns: "default", name: n, cells: [n] });

function withModel(fn: (m: TableModel) => void) {
  createRoot((dispose) => {
    const m = createTableModel();
    m.apply(cols);
    m.apply({ id: "1", t: "rows", rows: ["a", "b", "c", "d", "e"].map(row) });
    fn(m);
    m.dispose();
    dispose();
  });
}
const marked = (m: TableModel) => m.markedRows().map((r) => r.row.name);

describe("row marks", () => {
  it("toggles and ranges from the last mark, either way", () => {
    withModel((m) => {
      m.moveTo(3);
      m.toggleMark(m.selectedKey()!);
      m.moveTo(1);
      m.markRange();
      expect(marked(m)).toEqual(["b", "c", "d"]);
      m.toggleMark("c");
      expect(marked(m)).toEqual(["b", "d"]);
      m.clearMarks();
      // With no mark to start from, the range is the cursor row.
      m.markRange();
      expect(marked(m)).toEqual(["b"]);
    });
  });

  it("marks the rows shown, keeps those a filter hides and counts them", () => {
    withModel((m) => {
      m.toggleMark("a");
      m.setFilter("c");
      m.markAll();
      expect(m.markedCount()).toBe(2);
      expect(m.hiddenMarked()).toBe(1);
      expect(marked(m)).toEqual(["c", "a"]);
    });
  });

  it("drops the mark of a row that is gone, and all marks with the list", () => {
    withModel((m) => {
      m.markAll();
      m.apply({ id: "1", t: "diff", del: ["b"] });
      expect(marked(m)).toEqual(["a", "c", "d", "e"]);
      m.clear(false, true);
      expect(m.markedCount()).toBe(0);
    });
  });
});

describe("mark keys", () => {
  const ctxs: KeyCtx[] = ["global", "nav", "table", "res", "marks", "pod", "delete"];
  const key = (k: string, ctrlKey = false) => bindingFor({ key: k, ctrlKey, metaKey: false, altKey: false, target: null }, ctxs)?.action;
  it("are bound in lists and clash with no other key there", () => {
    expect(key(" ")).toBe("markRow");
    expect(key(" ", true)).toBe("markRange");
    expect(key("a", true)).toBe("markAll");
    expect(key("\\", true)).toBe("markClear");
    expect(["space", "ctrl-space", "ctrl-a", "ctrl-\\"]).toEqual([" ", "C- ", "C-a", "C-\\"].map(displayKey));
  });
});
