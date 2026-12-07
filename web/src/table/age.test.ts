import { describe, expect, it } from "vitest";
import { humanDuration, liveAge } from "./age";

describe("humanDuration (API server format)", () => {
  it.each([
    [-5, "0s"],
    [0, "0s"],
    [45, "45s"],
    [119, "119s"],
    [120, "2m"],
    [530, "8m50s"],
    [600, "10m"],
    [179 * 60 + 59, "179m"],
    [3 * 3600 + 54 * 60, "3h54m"],
    [5 * 3600, "5h"],
    [30 * 3600, "30h"],
    [3 * 86400 + 2 * 3600, "3d2h"],
    [4 * 86400, "4d"],
    [400 * 86400, "400d"],
    [3 * 365 * 86400 + 10 * 86400, "3y10d"],
    [3 * 365 * 86400, "3y"],
    [9 * 365 * 86400, "9y"],
  ])("%d s -> %s", (s, want) => {
    expect(humanDuration(s)).toBe(want);
  });
});

describe("liveAge", () => {
  it("adds the time since the row arrived", () => {
    expect(liveAge("38s", 1_000, 1_000)).toBe("38s");
    expect(liveAge("38s", 1_000, 31_000)).toBe("68s");
    expect(liveAge("8m50s", 0, 20_000)).toBe("9m10s");
    expect(liveAge("3d2h", 0, 3600_000)).toBe("3d3h");
  });
  it("leaves unknown forms alone", () => {
    expect(liveAge("<unknown>", 0, 99_000)).toBe("<unknown>");
    expect(liveAge("", 0, 99_000)).toBe("");
  });
});
