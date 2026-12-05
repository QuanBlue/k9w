import { describe, expect, it } from "vitest";
import { ctxLabel, ctxPercent, ctxTitle, ctxWarn, fmtTokens, usageLabel } from "./context";

describe("fmtTokens", () => {
  it("uses k and M", () => {
    expect(fmtTokens(0)).toBe("0");
    expect(fmtTokens(999)).toBe("999");
    expect(fmtTokens(1000)).toBe("1k");
    expect(fmtTokens(11700)).toBe("11.7k");
    expect(fmtTokens(86854)).toBe("86.9k");
    expect(fmtTokens(128000)).toBe("128k");
    expect(fmtTokens(1_500_000)).toBe("1.5M");
    expect(fmtTokens(-5)).toBe("0");
  });
});

describe("ctx meter", () => {
  it("shows the share with the fraction it is computed from", () => {
    const c = { used: 11700, max: 128000 };
    expect(ctxPercent(c)).toBe(9);
    expect(ctxLabel(c)).toBe("context 9% · 11.7k / 128k");
    expect(ctxWarn(c)).toBe(false);
    expect(ctxTitle(c)).toContain("11,700 of 128,000");
  });
  it("caps at 100 and warns above 75", () => {
    expect(ctxPercent({ used: 200, max: 100 })).toBe(100);
    expect(ctxWarn({ used: 80, max: 100 })).toBe(true);
  });
  it("is empty when unknown", () => {
    expect(ctxLabel(null)).toBe("");
    expect(ctxLabel({ used: 5, max: 0 })).toBe("");
  });
  it("labels the cumulative usage", () => {
    expect(usageLabel({ in: 86854, out: 13008 })).toBe("used 86.9k in / 13k out");
    expect(usageLabel({ in: 0, out: 0 })).toBe("");
  });
});

describe("ctxWarn and ctxTitle", () => {
  it("flags warning above CTX_WARN and formats tooltip title", async () => {
    const { ctxWarn, ctxTitle, usageTitle } = await import("./context");
    expect(ctxWarn(null)).toBe(false);
    expect(ctxWarn({ used: 75, max: 100 })).toBe(false);
    expect(ctxWarn({ used: 76, max: 100 })).toBe(true);
    expect(ctxTitle(null)).toBe("");
    expect(ctxTitle({ used: 1000, max: 10000 })).toContain("1,000 of 10,000");
    expect(usageTitle).toContain("Tokens billed");
  });
});
