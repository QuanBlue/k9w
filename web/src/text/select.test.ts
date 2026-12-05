import { afterEach, describe, expect, it, vi } from "vitest";
import { posOf, sliceLines } from "./select";

const L = ["apiVersion: v1", "kind: Pod", "", "metadata:", "  name: web"];

describe("copy from the text view", () => {
  it("one line, part of it", () => {
    expect(sliceLines(L, { line: 1, col: 6 }, { line: 1, col: 9 })).toBe("Pod");
  });
  it("across lines: one newline between them, blank lines kept once", () => {
    expect(sliceLines(L, { line: 1, col: 0 }, { line: 3, col: 9 })).toBe("kind: Pod\n\nmetadata:");
  });
  it("either drag direction", () => {
    expect(sliceLines(L, { line: 4, col: 4 }, { line: 3, col: 0 })).toBe("metadata:\n  na");
  });
  it("past the start or end of a line or the text snaps to the bounds", () => {
    expect(sliceLines(L, { line: -2, col: 5 }, { line: 0, col: 3 })).toBe("api");
    expect(sliceLines(L, { line: 0, col: 12 }, { line: 1, col: Infinity })).toBe("v1\nkind: Pod");
    expect(sliceLines(L, { line: 3, col: 0 }, { line: 99, col: 0 })).toBe("metadata:\n  name: web");
  });
  it("nothing to copy", () => {
    expect(sliceLines([], { line: 0, col: 0 }, { line: 0, col: 1 })).toBe("");
  });
});

class FakeEl {
  nodeType = 1;
  parentElement: FakeEl | null = null;
  childNodes: (FakeEl | FakeText)[] = [];
  dataset: Record<string, string> = {};
  constructor(line?: number) {
    if (line !== undefined) this.dataset.i = String(line);
  }
  append(...kids: (FakeEl | FakeText)[]) {
    for (const k of kids) {
      k.parentElement = this;
      this.childNodes.push(k);
    }
    return this;
  }
  contains(target: unknown): boolean {
    if (target === this) return true;
    return this.childNodes.some((c) => c === target || (c instanceof FakeEl && c.contains(target)));
  }
  matches(sel: string): boolean {
    return sel === "[data-i]" && this.dataset.i !== undefined;
  }
  closest(sel: string): FakeEl | null {
    let cur: FakeEl | null = this;
    while (cur) {
      if (cur.matches(sel)) return cur;
      cur = cur.parentElement;
    }
    return null;
  }
  querySelectorAll(sel: string): FakeEl[] {
    const out: FakeEl[] = [];
    for (const c of this.childNodes) {
      if (c instanceof FakeEl) {
        if (c.matches(sel)) out.push(c);
        out.push(...c.querySelectorAll(sel));
      }
    }
    return out;
  }
}

class FakeText {
  nodeType = 3;
  parentElement: FakeEl | null = null;
  constructor(public text: string) {}
}

describe("posOf", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("returns null when outside root or detached", () => {
    const root = new FakeEl();
    const outside = new FakeEl(0);
    const detachedText = new FakeText("hi");
    expect(posOf(outside as unknown as Node, 0, root as unknown as Element)).toBeNull();
    expect(posOf(detachedText as unknown as Node, 0, root as unknown as Element)).toBeNull();
  });

  it("measures column offset inside a data-i line using Range", () => {
    let endOffset = 0;
    vi.stubGlobal("document", {
      createRange: () => ({
        setStart: vi.fn(),
        setEnd: (_n: unknown, o: number) => {
          endOffset = o;
        },
        toString: () => "x".repeat(endOffset),
      }),
    });
    const root = new FakeEl();
    const line = new FakeEl(4);
    const span = new FakeEl();
    const text = new FakeText("hello");
    span.append(text);
    line.append(span);
    root.append(line);

    expect(posOf(text as unknown as Node, 3, root as unknown as Element)).toEqual({ line: 4, col: 3 });
  });

  it("snaps container points between lines forward, backward, or to the last line", () => {
    vi.stubGlobal("HTMLElement", FakeEl);
    const root = new FakeEl();
    const spacer = new FakeText(" ");
    const emptyBox = new FakeEl();
    const wrap = new FakeEl().append(new FakeEl(1), new FakeEl(2));
    const direct = new FakeEl(5);
    const tailText = new FakeText("gap");
    root.append(spacer, emptyBox, wrap, direct, tailText);

    // Offset before wrap snaps forward to first nested line (col 0)
    expect(posOf(root as unknown as Node, 0, root as unknown as Element)).toEqual({ line: 1, col: 0 });
    // Offset at direct line snaps forward to direct line (col 0)
    expect(posOf(root as unknown as Node, 3, root as unknown as Element)).toEqual({ line: 5, col: 0 });
    // Offset past direct line snaps backward to direct line (col Infinity)
    expect(posOf(root as unknown as Node, 5, root as unknown as Element)).toEqual({ line: 5, col: Infinity });

    // Backward search into nested container picks its last line
    const root2 = new FakeEl().append(wrap, emptyBox);
    expect(posOf(root2 as unknown as Node, 2, root2 as unknown as Element)).toEqual({ line: 2, col: Infinity });

    // Text node directly under root (not inside a line) falls back to last line in root
    expect(posOf(tailText as unknown as Node, 0, root as unknown as Element)).toEqual({ line: 5, col: Infinity });

    // Empty root with no [data-i] returns null
    const emptyRoot = new FakeEl().append(new FakeEl());
    expect(posOf(emptyRoot as unknown as Node, 0, emptyRoot as unknown as Element)).toBeNull();

    // Line ancestor outside root is ignored
    const outerLine = new FakeEl(9);
    outerLine.append(emptyRoot);
    expect(posOf(emptyRoot as unknown as Node, 0, emptyRoot as unknown as Element)).toBeNull();
  });
});
