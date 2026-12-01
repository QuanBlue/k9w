import { describe, expect, it } from "vitest";
import { humanBytes, storeNote } from "./StoredConvs";

describe("stored conversations in the admin console", () => {
  it("shows sizes in words", () => {
    expect(humanBytes(900)).toBe("900 B");
    expect(humanBytes(1536)).toBe("1.5 KiB");
    expect(humanBytes(3 * 1024 * 1024)).toBe("3.0 MiB");
  });
  it("says where they are kept", () => {
    expect(storeNote("secret")).toContain("k9w-conv-0");
    expect(storeNote("file")).toContain("conversations directory");
    expect(storeNote("off")).toBe("The assistant is off.");
  });
});
