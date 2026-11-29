import { describe, expect, it } from "vitest";
import { diffStat, unifiedDiff } from "./diff";

const fmt = (s: string, t: string) => unifiedDiff(s, t).map((l) => (l.kind === "@" ? l.text : l.kind + l.text));

describe("line diff", () => {
  it("is empty for equal texts", () => {
    expect(unifiedDiff("a\nb\n", "a\nb\n")).toEqual([]);
    expect(unifiedDiff("", "")).toEqual([]);
  });

  it("shows a changed line with its context", () => {
    expect(fmt("a\nb\nc\n", "a\nB\nc\n")).toEqual(["@@ -1,3 +1,3 @@", " a", "-b", "+B", " c"]);
  });

  it("an added and a removed line", () => {
    expect(fmt("a\nb\n", "a\nb\nc\n")).toEqual(["@@ -1,2 +1,3 @@", " a", " b", "+c"]);
    expect(fmt("a\nb\nc\n", "a\nc\n")).toEqual(["@@ -1,3 +1,2 @@", " a", "-b", " c"]);
  });

  it("limits context to three lines and splits far-apart changes into hunks", () => {
    const before = Array.from({ length: 30 }, (_, i) => `l${i + 1}`).join("\n") + "\n";
    const after = before.replace("l2\n", "L2\n").replace("l28\n", "L28\n");
    const d = fmt(before, after);
    expect(d.filter((l) => l.startsWith("@@"))).toEqual(["@@ -1,5 +1,5 @@", "@@ -25,6 +25,6 @@"]);
    expect(d).toContain("-l2");
    expect(d).toContain("+L28");
    expect(d).not.toContain(" l15");
  });

  it("nearby changes share one hunk", () => {
    const d = fmt("a\nb\nc\nd\ne\nf\n", "A\nb\nc\nd\ne\nF\n");
    expect(d.filter((l) => l.startsWith("@@"))).toHaveLength(1);
  });

  it("works for a whole new or deleted text", () => {
    expect(fmt("", "x\ny\n")).toEqual(["@@ -0,0 +1,2 @@", "+x", "+y"]);
    expect(fmt("x\ny\n", "")).toEqual(["@@ -1,2 +0,0 @@", "-x", "-y"]);
  });

  it("reorders as remove plus add, and keeps repeated lines straight", () => {
    const d = unifiedDiff("a\nb\na\nb\n", "a\nb\nb\n");
    expect(diffStat(d)).toEqual({ added: 0, removed: 1 });
  });

  it("counts added and removed lines", () => {
    expect(diffStat(unifiedDiff("replicas: 1\nx: 1\n", "replicas: 3\nx: 1\ny: 2\n"))).toEqual({ added: 2, removed: 1 });
  });

  it("treats CRLF like LF and ignores the final newline", () => {
    expect(unifiedDiff("a\r\nb\r\n", "a\nb")).toEqual([]);
  });

  it("falls back to remove-all then add-all for very large inputs", () => {
    const a = Array.from({ length: 2500 }, (_, i) => `a${i}`).join("\n");
    const b = Array.from({ length: 2500 }, (_, i) => `b${i}`).join("\n");
    const d = unifiedDiff(a, b);
    expect(diffStat(d)).toEqual({ added: 2500, removed: 2500 });
  });

  it("a 3000-line change: every changed line is in the result (nothing is cut for the card)", () => {
    const n = 3000;
    const before = Array.from({ length: n }, (_, i) => `old${i}`).join("\n") + "\n";
    const after = Array.from({ length: n }, (_, i) => `new${i}`).join("\n") + "\n";
    const d = unifiedDiff(before, after);
    expect(diffStat(d)).toEqual({ added: n, removed: n });
    const text = d.map((l) => l.kind + l.text);
    for (let i = 0; i < n; i += 1) {
      expect(text[i + 1]).toBe(`-old${i}`);
      expect(text[n + i + 1]).toBe(`+new${i}`);
    }
  });
});
