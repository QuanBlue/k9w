import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRoot } from "solid-js";
import { createTableModel, HIGHLIGHT_MS, ROW_H } from "./model";

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

describe("TableModel", () => {
  it("handles stale frames, selection, movement, paging, viewport scrolling, and highlights", () => {
    createRoot((dispose) => {
      const m = createTableModel();
      const scrolls: number[] = [];
      m.onScrollRequest = (top) => scrolls.push(top);

      expect(m.selectedKey()).toBeUndefined();
      expect(m.selectedRow()).toBeUndefined();
      expect(m.row("missing")()).toBeUndefined();
      m.move(1); // empty -> no-op
      m.markRange(); // empty -> no-op
      expect(m.toggleSort("NAME")).toBe(true); // nothing selected to keep in view
      m.setSort({ col: "", desc: false });
      m.clearMarks(); // none: no change

      m.apply({
        id: "1",
        t: "cols",
        cols: [
          { name: "NAME", priority: 0 },
          { name: "CPU", priority: 0 },
          { name: "STATUS", priority: 0 },
        ],
      });
      m.apply({
        id: "1",
        t: "rows",
        rows: [
          { uid: "1", ns: "d", name: "a", cells: ["a", "10m", "Running"] },
          { uid: "2", ns: "d", name: "b", cells: ["b", "20m", "Running"] },
          { uid: "3", ns: "d", name: "c", cells: ["c", "30m", "Running"] },
          { uid: "4", ns: "d", name: "d", cells: ["d", "40m", "Running"] },
        ],
      });

      expect(m.total()).toBe(4);
      expect(m.hasUsage("CPU")).toBe(true);
      expect(m.selectedKey()).toBe("1");
      expect(m.selectedRow()?.name).toBe("a");
      expect(m.receivedAt("missing")).toBeGreaterThan(0);

      // Viewport scrolling down and back up
      m.setViewport(0, ROW_H * 2);
      m.move(3);
      expect(m.selectedIndex()).toBe(3);
      expect(scrolls.at(-1)).toBe(ROW_H * 2);
      m.setViewport(ROW_H * 2, ROW_H * 2);
      m.page(-1);
      expect(m.selectedIndex()).toBe(2);
      m.move(-2);
      expect(m.selectedIndex()).toBe(0);
      expect(scrolls.at(-1)).toBe(0);

      // selectKeyWhere
      m.selectKeyWhere((r) => r.name === "c");
      expect(m.selectedKey()).toBe("3");
      m.selectKeyWhere((r) => r.name === "nope");
      expect(m.selectedKey()).toBe("3");

      // Stale state set on stale frame, cleared on err or cols
      m.apply({ id: "1", t: "stale", code: 503, message: "lagging" });
      expect(m.stale()?.message).toBe("lagging");
      m.apply({ id: "1", t: "stale", code: 503, message: "still lagging" });
      expect(m.stale()?.message).toBe("lagging"); // keeps original since
      m.apply({ id: "1", t: "err", code: 500, message: "boom" });
      expect(m.stale()).toBeNull();
      expect(m.error()?.message).toBe("boom");

      // Diff highlight sweep
      m.apply({
        id: "1",
        t: "cols",
        cols: [{ name: "NAME", priority: 0 }],
      });
      m.apply({
        id: "1",
        t: "rows",
        rows: [{ uid: "1", ns: "d", name: "a", cells: ["a"] }],
      });
      m.apply({
        id: "1",
        t: "diff",
        add: [{ uid: "2", ns: "d", name: "b", cells: ["b"] }],
        upd: [{ uid: "1", ns: "d", name: "a", cells: ["a2"] }],
      });
      expect(m.highlight("2")).toBe("add");
      expect(m.highlight("1")).toBe("mod");
      vi.advanceTimersByTime(500);
      expect(m.highlight("2")).toBe("add");
      vi.advanceTimersByTime(HIGHLIGHT_MS);
      expect(m.highlight("2")).toBeNull();
      expect(m.highlight("1")).toBeNull();

      // Update and delete the same row in one diff frame
      m.apply({
        id: "1",
        t: "diff",
        upd: [{ uid: "2", ns: "d", name: "b", cells: ["b2"] }],
        del: ["2"],
      });
      expect(m.row("2")()).toBeUndefined();

      // toggleSort (descFirst and missing column) & setSort
      expect(m.toggleSort("NOPE")).toBe(false);
      expect(m.toggleSort("NAME", true)).toBe(true);
      expect(m.sort()).toEqual({ col: "NAME", desc: true });
      m.setSort({ col: "NOPE", desc: false });
      expect(m.sort()).toEqual({ col: "NAME", desc: true });
      m.setSort({ col: "NAME", desc: false });
      expect(m.sort()).toEqual({ col: "NAME", desc: false });

      // Unmarking the anchor forgets it: a range then marks only the selected row
      m.apply({ id: "1", t: "diff", add: [{ uid: "3", ns: "d", name: "c", cells: ["c"] }, { uid: "4", ns: "d", name: "d", cells: ["d"] }] });
      expect(m.keys()).toEqual(["1", "3", "4"]);
      m.toggleMark("3");
      m.toggleMark("3");
      expect(m.isMarked("3")).toBe(false);
      m.select(2);
      m.markRange();
      expect(m.markedRows().map((r) => r.key)).toEqual(["4"]);
      // While a new snapshot loads, a mark stays but has no row to give yet
      m.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }] });
      expect(m.markedCount()).toBe(1);
      expect(m.markedRows()).toEqual([]);
      m.apply({ id: "1", t: "rows", rows: [{ uid: "4", ns: "d", name: "d", cells: ["d"] }, { uid: "1", ns: "d", name: "a", cells: ["a2"] }] });
      expect(m.markedRows().map((r) => r.key)).toEqual(["4"]);
      m.clearMarks();

      // Clear with keep=true vs keep=false
      m.setFilter("a");
      expect(m.keys()).toEqual(["1"]);
      m.setFilter("^a2$"); // regex filter exercises data.fields()
      expect(m.keys()).toEqual(["1"]);
      m.clear(false, true);
      expect(m.filter()).toBe("^a2$");
      m.clear(true, false);
      expect(m.filter()).toBe("");
      expect(m.total()).toBe(0);

      m.dispose();
      dispose();
    });
  });
});

describe("a stale frame with a reason", () => {
  it("keeps why the data is stale", () => {
    createRoot((dispose) => {
      const m = createTableModel();
      m.apply({ id: "1", t: "stale", code: 503, message: "slow", reason: "apiserver_timeout" });
      expect(m.stale()).toMatchObject({ code: 503, message: "slow", reason: "apiserver_timeout" });
      dispose();
    });
  });
});
