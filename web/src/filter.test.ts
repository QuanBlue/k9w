import { describe, expect, it } from "vitest";
import { filterKeys, highlightSpans, matches, parseFilter, spanRuns } from "./filter";
import { locate } from "./table/paintHits";

describe("filter", () => {
  const text = new Map([
    ["1", "default api-1 running"],
    ["2", "default web-2 crashloopbackoff"],
    ["3", "default api-3 pending"],
  ]);
  const order = ["1", "2", "3"];

  it.each([
    ["", ["1", "2", "3"]],
    ["   ", ["1", "2", "3"]],
    ["api", ["1", "3"]],
    ["API", ["1", "3"]],
    ["!api", ["2"]],
    ["! api", ["2"]],
    ["!", ["1", "2", "3"]],
    ["crash", ["2"]],
    ["nomatch", []],
    ["!nomatch", ["1", "2", "3"]],
  ])("%j -> %j", (f, want) => {
    expect(filterKeys(order, text, f)).toEqual(want);
  });

  it("parseFilter lower-cases and detects inversion", () => {
    expect(parseFilter("!Foo")).toEqual({ needle: "foo", invert: true });
    expect(parseFilter("")).toBeNull();
    expect(matches("anything", null)).toBe(true);
  });

  it("handles missing text entries and default name getter for fuzzy filter", () => {
    expect(filterKeys(["missing"], text, "api")).toEqual([]);
    expect(filterKeys(order, text, "-f api")).toEqual([]);
  });
});

describe("filter highlight", () => {
  const spans = (text: string, raw: string) => highlightSpans(text, parseFilter(raw));
  it("marks every occurrence of plain text, ignoring case", () => {
    expect(spans("Api-api-web", "api")).toEqual([
      [0, 3],
      [4, 7],
    ]);
    expect(spans("web", "api")).toEqual([]);
  });
  it("marks the matches of an expression", () => {
    expect(spans("web-12 db-7", String.raw`\d+`)).toEqual([
      [4, 6],
      [10, 11],
    ]);
    expect(spans("nginx-abc", "^nginx")).toEqual([[0, 5]]);
    expect(spans("a-nginx", "^nginx")).toEqual([]);
    expect(spans("foo bar", "fo+|ba")).toEqual([
      [0, 3],
      [4, 6],
    ]);
  });
  it("marks nothing for no filter, an inverted filter or an empty text", () => {
    expect(highlightSpans("api", null)).toEqual([]);
    expect(spans("web", "!api")).toEqual([]);
    expect(spans("", "api")).toEqual([]);
  });
  it("cuts a text into runs without losing a character", () => {
    const runs = spanRuns("a<b>&c", [[1, 4]]);
    expect(runs).toEqual([
      { text: "a", hit: false },
      { text: "<b>", hit: true },
      { text: "&c", hit: false },
    ]);
    expect(runs.map((r) => r.text).join("")).toBe("a<b>&c");
    expect(spanRuns("abc", [])).toEqual([{ text: "abc", hit: false }]);
  });
  it("cuts runs that start at the beginning, touch each other or end at the end", () => {
    expect(spanRuns("abcd", [
      [0, 1],
      [1, 2],
      [3, 4],
    ])).toEqual([
      { text: "a", hit: true },
      { text: "b", hit: true },
      { text: "c", hit: false },
      { text: "d", hit: true },
    ]);
  });
  it("marks nothing when lower-casing changes the text's length (the spans would be off)", () => {
    expect("İstanbul".toLowerCase().length).not.toBe("İstanbul".length);
    expect(spans("İstanbul", "stan")).toEqual([]);
  });
  it("an expression without spans marks nothing", () => {
    expect(highlightSpans("abc", { needle: "b", invert: false, test: () => true })).toEqual([]);
  });
  it("expressions: paths that meet again, an empty match at the start, and texts too long to mark", () => {
    expect(spans("xb", "(a?)?b")).toEqual([[1, 2]]);
    expect(spans("bab", "a*")).toEqual([[1, 2]]);
    expect(spans("a".repeat(401), "a+")).toEqual([]);
    expect(spans("a".repeat(400), "a+")).toEqual([[0, 400]]);
  });
});

describe("locate (filter paint)", () => {
  it("maps text spans to text nodes and offsets", () => {
    expect(locate([7], [[0, 7]])).toEqual([[[0, 0], [0, 7]]]);
    expect(locate([3, 4], [[2, 5]])).toEqual([[[0, 2], [1, 2]]]);
    // A start on a boundary is in the next node, an end in the node before.
    expect(locate([3, 4], [[3, 7]])).toEqual([[[1, 0], [1, 4]]]);
    expect(locate([3, 4], [[0, 3]])).toEqual([[[0, 0], [0, 3]]]);
  });
});
