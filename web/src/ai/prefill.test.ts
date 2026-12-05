import { describe, expect, it } from "vitest";
import { prefillAssistant, prefillText, takePrefill } from "./prefill";

describe("ai/prefill", () => {
  it("stores pending text and returns it once via takePrefill", () => {
    expect(prefillText()).toBeNull();
    expect(takePrefill()).toBeNull();

    prefillAssistant("Why is pod web-1 crashing?");
    expect(prefillText()).toBe("Why is pod web-1 crashing?");
    expect(takePrefill()).toBe("Why is pod web-1 crashing?");
    expect(prefillText()).toBeNull();
    expect(takePrefill()).toBeNull();
  });
});
