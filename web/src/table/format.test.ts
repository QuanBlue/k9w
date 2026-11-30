import { describe, expect, it } from "vitest";
import { formatBytes, formatCell, usedClass } from "./format";
import { isNumericCol } from "./layout";

describe("formatBytes", () => {
  it("uses binary units", () => {
    expect(formatBytes(0)).toBe("0");
    expect(formatBytes(512)).toBe("512");
    expect(formatBytes(740 * 1024)).toBe("740Ki");
    expect(formatBytes(512 * 2 ** 20)).toBe("512Mi");
    expect(formatBytes(Math.round(1.2 * 2 ** 30))).toBe("1.2Gi");
    expect(formatBytes(2 * 2 ** 30)).toBe("2Gi");
    expect(formatBytes(15.4 * 2 ** 30)).toBe("15Gi");
    expect(formatBytes(3 * 2 ** 40)).toBe("3Ti");
  });
  it("does not show 1024 of a unit", () => {
    expect(formatBytes(1023.9 * 1024)).toBe("1Mi");
    expect(formatBytes(1024)).toBe("1Ki");
  });
  it("shows n/a for what is not a size", () => {
    expect(formatBytes(-1)).toBe("n/a");
    expect(formatBytes(Number.NaN)).toBe("n/a");
  });
});

describe("formatCell", () => {
  it("formats byte columns only, and leaves n/a alone", () => {
    const bytes = { name: "USED", priority: 0, type: "bytes" };
    expect(formatCell(bytes, 1048576)).toBe("1Mi");
    expect(formatCell(bytes, "n/a")).toBe("n/a");
    expect(formatCell({ name: "RESTARTS", priority: 0, type: "integer" }, 1048576)).toBe("1048576");
    expect(formatCell(undefined, null)).toBe("<none>");
  });
});

describe("volume columns", () => {
  it("are right-aligned", () => {
    expect(isNumericCol({ name: "USED", priority: 0, type: "bytes" })).toBe(true);
    expect(isNumericCol({ name: "%USED", priority: 0, type: "integer" })).toBe(true);
    expect(isNumericCol({ name: "%USED", priority: 0, type: "string" })).toBe(true);
  });
  it("colour %USED by thresholds", () => {
    expect(usedClass("%USED", "74")).toBeUndefined();
    expect(usedClass("%USED", "75")).toBe("pct-warn");
    expect(usedClass("%USED", "89")).toBe("pct-warn");
    expect(usedClass("%USED", "90")).toBe("pct-hot");
    expect(usedClass("%USED", "100")).toBe("pct-hot");
    expect(usedClass("%USED", "n/a")).toBeUndefined();
    expect(usedClass("USED", "99")).toBeUndefined();
  });
});
