import { describe, expect, it } from "vitest";
import { count } from "./count";

describe("count", () => {
  it("only one is singular", () => {
    expect([0, 1, 2].map((n) => count(n, "row"))).toEqual(["0 rows", "1 row", "2 rows"]);
  });
});
