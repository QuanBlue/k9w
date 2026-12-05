import { describe, expect, it } from "vitest";
import { filterKeys, matches, parseFilter } from "./filter";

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
