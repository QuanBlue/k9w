// The "/" filter's paint (paintHits.ts) with a fake Custom Highlight API, tree walker, ranges,
// MutationObserver and animation frames: which text ranges end up in the one "filter-hit" highlight.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { parseFilter } from "../filter";
import { FILTER_HIT, locate, paintHits } from "./paintHits";

class FakeText {
  constructor(public data: string) {}
}
class FakeCell {
  constructor(public texts: FakeText[]) {}
}
class FakeRange {
  start?: [FakeText, number];
  end?: [FakeText, number];
  setStart(n: FakeText, o: number) {
    this.start = [n, o];
  }
  setEnd(n: FakeText, o: number) {
    this.end = [n, o];
  }
  get text() {
    return `${this.start![0].data}@${this.start![1]}..${this.end![0].data}@${this.end![1]}`;
  }
}
class FakeHighlight {
  ranges: FakeRange[] = [];
  add(r: FakeRange) {
    this.ranges.push(r);
  }
  clear() {
    this.ranges = [];
  }
}

let frames: Map<number, () => void>;
let nextFrame: number;
let observers: { cb: () => void; disconnected: boolean; opts?: unknown }[];
let highlights: Map<string, FakeHighlight>;

beforeEach(() => {
  frames = new Map();
  nextFrame = 1;
  observers = [];
  highlights = new Map();
  vi.stubGlobal("CSS", { highlights });
  vi.stubGlobal("Highlight", FakeHighlight);
  vi.stubGlobal("NodeFilter", { SHOW_TEXT: 4 });
  vi.stubGlobal("requestAnimationFrame", (f: () => void) => {
    const id = nextFrame++;
    frames.set(id, f);
    return id;
  });
  vi.stubGlobal("cancelAnimationFrame", (id: number) => frames.delete(id));
  vi.stubGlobal(
    "MutationObserver",
    class {
      o: { cb: () => void; disconnected: boolean; opts?: unknown };
      constructor(cb: () => void) {
        this.o = { cb, disconnected: false };
        observers.push(this.o);
      }
      observe(_root: unknown, opts: unknown) {
        this.o.opts = opts;
      }
      disconnect() {
        this.o.disconnected = true;
      }
    },
  );
  vi.stubGlobal("document", {
    createRange: () => new FakeRange(),
    createTreeWalker: (cell: FakeCell, what: number) => {
      expect(what).toBe(4);
      let i = 0;
      return { nextNode: () => cell.texts[i++] ?? null };
    },
  });
});
afterEach(() => vi.unstubAllGlobals());

const flush = () => {
  const fs = [...frames.values()];
  frames.clear();
  fs.forEach((f) => f());
};
const root = (cells: FakeCell[], expectSel = ".cell") =>
  ({
    querySelectorAll: (sel: string) => {
      expect(sel).toBe(expectSel);
      return cells;
    },
  }) as unknown as HTMLElement;
const painted = () => highlights.get(FILTER_HIT)?.ranges.map((r) => r.text) ?? [];

describe("paintHits", () => {
  it("paints every match over the cells' text nodes, across node boundaries", () => {
    const a = new FakeText("web-");
    const b = new FakeText("1");
    const cells = [new FakeCell([a, b]), new FakeCell([new FakeText("api-web")]), new FakeCell([]), new FakeCell([new FakeText("db")])];
    const stop = paintHits(root(cells), ".cell", () => parseFilter("web"));
    expect(observers[0]!.opts).toEqual({ subtree: true, childList: true, characterData: true });
    expect(painted()).toEqual([]); // on the next frame
    flush();
    expect(painted()).toEqual(["web-@0..web-@3", "api-web@4..api-web@7"]);
    // a span over two text nodes
    const stop2 = paintHits(root([new FakeCell([a, b])]), ".cell", () => parseFilter("b-1"));
    flush();
    expect(painted()).toContain("web-@2..1@1");
    stop2();
    expect(painted()).not.toContain("web-@2..1@1");
    stop();
    expect(painted()).toEqual([]);
    expect(observers.every((o) => o.disconnected)).toBe(true);
  });

  it("repaints once per frame when the cells change, and paints nothing without a filter", () => {
    let f = parseFilter("x");
    const cells = [new FakeCell([new FakeText("xx")])];
    const stop = paintHits(root(cells), ".cell", () => f) as (() => void) & { repaint: () => void };
    flush();
    expect(painted()).toEqual(["xx@0..xx@1", "xx@1..xx@2"]);
    f = null;
    observers[0]!.cb();
    observers[0]!.cb(); // the same frame
    expect(frames.size).toBe(1);
    flush();
    expect(painted()).toEqual([]);
    f = parseFilter("xx");
    stop.repaint();
    flush();
    expect(painted()).toEqual(["xx@0..xx@2"]);
    // stopped with a frame pending: the frame is dropped
    stop.repaint();
    expect(frames.size).toBe(1);
    stop();
    expect(frames.size).toBe(0);
    expect(painted()).toEqual([]);
  });

  it("reuses the highlight that is already registered", () => {
    const existing = new FakeHighlight();
    highlights.set(FILTER_HIT, existing);
    const stop = paintHits(root([new FakeCell([new FakeText("ab")])]), ".cell", () => parseFilter("a"));
    flush();
    expect(highlights.get(FILTER_HIT)).toBe(existing);
    expect(existing.ranges).toHaveLength(1);
    stop();
  });

  it("does nothing in a browser without the Custom Highlight API", () => {
    vi.stubGlobal("Highlight", undefined);
    const stop = paintHits(root([]), ".cell", () => parseFilter("a"));
    expect(frames.size).toBe(0);
    expect(observers).toHaveLength(0);
    expect(stop()).toBeUndefined();
    vi.stubGlobal("CSS", undefined);
    paintHits(root([]), ".cell", () => parseFilter("a"))();
    vi.stubGlobal("CSS", {});
    paintHits(root([]), ".cell", () => parseFilter("a"))();
    expect(observers).toHaveLength(0);
  });
});

describe("locate", () => {
  it("puts a position past the last node at the end of the last node, and copes with no nodes", () => {
    expect(locate([2, 3], [[1, 9]])).toEqual([[[0, 1], [1, 3]]]);
    expect(locate([], [[0, 1]])).toEqual([[[0, 0], [0, 0]]]);
  });
});
