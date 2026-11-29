import { describe, expect, it } from "vitest";
import { codeDigits } from "./CodeInput";

describe("codeDigits", () => {
  it("keeps digits only and caps at 6", () => {
    expect(codeDigits("12 3-45a6789")).toBe("123456");
    expect(codeDigits("123 456")).toBe("123456");
    expect(codeDigits("aerad")).toBe("");
    expect(codeDigits("")).toBe("");
    expect(codeDigits("42")).toBe("42");
  });
});
