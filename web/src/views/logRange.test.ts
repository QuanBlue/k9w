import { describe, expect, it } from "vitest";
import { parseZonedInput } from "../timezone";
import { rangeProblem } from "./LogRange";

describe("rangeProblem", () => {
  const min = Date.parse("2026-12-21T09:00:00.400Z");
  const max = Date.parse("2026-12-21T10:00:00Z");
  const at = (hm: string) => Date.parse(`2026-12-21T${hm}:00Z`);

  it("accepts a range inside the log, the first second included", () => {
    expect(rangeProblem(at("09:00"), at("09:30"), min, max)).toBe("");
  });

  it("refuses what is missing, reversed or outside", () => {
    expect(rangeProblem(NaN, max, min, max)).toBe("Enter both times.");
    expect(rangeProblem(at("09:30"), at("09:10"), min, max)).toContain("before the end");
    expect(rangeProblem(at("07:00"), at("08:00"), min, max)).toContain("Nothing is logged then");
    expect(rangeProblem(at("08:00"), at("09:30"), min, max)).toContain("before the first line");
    expect(rangeProblem(at("09:30"), at("11:00"), min, max)).toContain("after the latest time");
  });
});

describe("parseZonedInput", () => {
  it("reads a wall time in the given zone", () => {
    expect(parseZonedInput("2026-12-21T16:00:30", "Asia/Ho_Chi_Minh")).toBe(Date.parse("2026-12-21T09:00:30Z"));
    expect(parseZonedInput("2026-07-01T12:00", "America/New_York")).toBe(Date.parse("2026-07-01T16:00:00Z"));
    expect(parseZonedInput("")).toBeNaN();
  });
});
