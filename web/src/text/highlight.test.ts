import { describe, expect, it } from "vitest";
import { findMatches, nextMatch, segments, tokenizeYaml } from "./highlight";

describe("text search", () => {
  const lines = ["apiVersion: v1", "kind: Pod", "metadata:", "  name: web-0", "  labels:", "    app: web"];
  it("finds case-insensitive matches with positions", () => {
    expect(findMatches(lines, "WEB")).toEqual([
      { line: 3, start: 8, end: 11 },
      { line: 5, start: 9, end: 12 },
    ]);
    expect(findMatches(lines, "")).toEqual([]);
    expect(findMatches(["aaaa"], "aa")).toHaveLength(2);
    expect(findMatches(["x".repeat(100)], "x", 10)).toHaveLength(10);
  });
  it("n / N wrap around", () => {
    const ms = findMatches(lines, "a");
    expect(nextMatch(ms, -1, 1)).toBe(0);
    expect(nextMatch(ms, -1, -1)).toBe(ms.length - 1);
    expect(nextMatch(ms, ms.length - 1, 1)).toBe(0);
    expect(nextMatch(ms, 0, -1)).toBe(ms.length - 1);
    expect(nextMatch([], 0, 1)).toBe(-1);
  });
});

const cls = (line: string) => tokenizeYaml(line).map((t) => [t.text, t.cls]);

describe("YAML colouring", () => {
  it("keys, strings, numbers, booleans, comments", () => {
    expect(cls("  name: web-0")).toEqual([
      ["  ", ""],
      ["name", "y-key"],
      [":", "y-punct"],
      [" ", ""],
      ["web-0", "y-str"],
    ]);
    expect(cls("replicas: 3 # scaled")).toEqual([
      ["replicas", "y-key"],
      [":", "y-punct"],
      [" ", ""],
      ["3 ", "y-num"],
      ["# scaled", "y-com"],
    ]);
    expect(cls('a: "x # not a comment"')).toEqual([
      ["a", "y-key"],
      [":", "y-punct"],
      [" ", ""],
      ['"x # not a comment"', "y-str"],
    ]);
    expect(cls("enabled: true").at(-1)).toEqual(["true", "y-bool"]);
    expect(cls("x: null").at(-1)).toEqual(["null", "y-bool"]);
    expect(cls("# full comment")).toEqual([["# full comment", "y-com"]]);
    expect(cls("---")).toEqual([["---", "y-doc"]]);
  });
  it("list items and block scalars", () => {
    expect(cls("- name: c")).toEqual([
      ["- ", "y-punct"],
      ["name", "y-key"],
      [":", "y-punct"],
      [" ", ""],
      ["c", "y-str"],
    ]);
    expect(cls("  - 80")).toEqual([
      ["  ", ""],
      ["- ", "y-punct"],
      ["80", "y-num"],
    ]);
    expect(cls("-")).toEqual([["-", "y-punct"]]);
    expect(cls("script: |").at(-1)).toEqual(["|", "y-punct"]);
    expect(cls("url: http://x:80/a")).toEqual([
      ["url", "y-key"],
      [":", "y-punct"],
      [" ", ""],
      ["http://x:80/a", "y-str"],
    ]);
  });
  it("text is preserved exactly", () => {
    for (const l of ["  a: b  # c", "- - x", "key:", 'k: "v"', "plain text line", "  image: nginx:1.27"]) {
      expect(tokenizeYaml(l).map((t) => t.text).join("")).toBe(l);
    }
  });
});

describe("segments (colour + search highlight)", () => {
  it("splits tokens at match boundaries and marks the current match", () => {
    const toks = tokenizeYaml("name: web-web");
    const segs = segments(toks, [
      [6, 9],
      [10, 13],
    ], 1);
    expect(segs.map((s) => s.text).join("")).toBe("name: web-web");
    expect(segs.filter((s) => s.cls.includes("m-")).map((s) => [s.text, s.cls])).toEqual([
      ["web", "y-str m-hit"],
      ["web", "y-str m-cur"],
    ]);
  });
  it("returns tokens unchanged when there are no match ranges", () => {
    const toks = tokenizeYaml("name: web");
    expect(segments(toks, [])).toEqual(toks);
  });
  it("a match spanning tokens is split per token", () => {
    const segs = segments(tokenizeYaml("ab: cd"), [[1, 5]]);
    expect(segs.filter((s) => s.cls.includes("m-hit")).map((s) => s.text)).toEqual(["b", ":", " ", "c"]);
  });
});
