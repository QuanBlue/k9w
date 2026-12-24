// The line tracker and suggestions: limits and the states where nothing changes.
import { describe, expect, it, vi } from "vitest";
import { bufferReadyForLine, builtinsForContext, clearShellHistory, historyForTarget, LineTracker, NODE_SUGGESTIONS, nextSegment, recordCommand, type BufferLike } from "./suggest";

describe("suggestion history", () => {
  it("offers node commands on a node, ignores blank records and keeps the newest 200", () => {
    clearShellHistory();
    expect(builtinsForContext("node")).toBe(NODE_SUGGESTIONS);
    recordCommand("", "ls");
    recordCommand("k", "   ");
    expect(historyForTarget("k")).toEqual([]);
    for (let i = 0; i < 205; i++) recordCommand("k", `c${i}`);
    expect(historyForTarget("k")).toHaveLength(200);
    expect(historyForTarget("k")[0]).toBe("c204");
    expect(nextSegment("")).toBe("");
    expect(nextSegment("/")).toBe("/");
  });
});

describe("line tracker edges", () => {
  it("ignores repeated screen switches, late accepts, empty pastes and pastes on an uncertain line", () => {
    const t = new LineTracker(vi.fn());
    t.onInput("ab");
    t.setAlternate(false);
    expect(t.activeLine).toBe("ab");
    t.accept("");
    t.onBinary();
    t.accept("c");
    t.onInput("\x7f");
    t.onInput("\x1b[200~\x1b[201~");
    t.onInput("\x1b[200~xy\x1b[201~");
    expect(t.line).toBe("ab");
    expect(t.confident).toBe(false);
  });
});

describe("buffer check", () => {
  const line = (text: string, isWrapped = false) => ({ isWrapped, translateToString: (_t?: boolean, from = 0, to = text.length) => text.slice(from, to).trimEnd() });
  const buf = (cursorX: number, cursorY: number, lines: (ReturnType<typeof line> | undefined)[]): BufferLike => ({ type: "normal", cursorX, cursorY, baseY: 0, viewportY: 0, getLine: (y) => lines[y] });

  it("refuses a cursor outside the line, a missing row and text wrapped below", () => {
    expect(bufferReadyForLine(buf(-1, 0, [line("ls")]), 80, "ls")).toBe(false);
    expect(bufferReadyForLine(buf(80, 0, [line("ls")]), 80, "ls")).toBe(false);
    expect(bufferReadyForLine(buf(2, 0, []), 80, "ls")).toBe(false);
    expect(bufferReadyForLine(buf(2, 0, [line("ls"), line("more", true)]), 80, "ls")).toBe(false);
  });

  it("stops at a wrapped row whose predecessor is gone", () => {
    let calls = 0;
    const b = buf(2, 1, []);
    const rows = [undefined, line("ls", true)];
    // The row above disappears between the wrap check and the read.
    b.getLine = (y) => (y === 0 ? (calls++, undefined) : rows[y]);
    expect(bufferReadyForLine(b, 80, "ls")).toBe(true);
  });
});
