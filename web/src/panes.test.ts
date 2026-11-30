import { describe, expect, it } from "vitest";
import { enterView, stepFromView } from "./panes";

describe("pane cycle", () => {
  it("walks the areas of the view, then the assistant, then the first area again", () => {
    // sidebar (0), content (1), assistant
    expect(stepFromView(0, 2, 1)).toBe(1);
    expect(stepFromView(1, 2, 1)).toBe("assistant");
    expect(enterView(2, 1)).toBe(0);
  });
  it("Shift-Tab walks the other way", () => {
    expect(stepFromView(1, 2, -1)).toBe(0);
    expect(stepFromView(0, 2, -1)).toBe("assistant");
    expect(enterView(2, -1)).toBe(1);
  });
  it("a view with one area goes straight to the assistant and back", () => {
    expect(stepFromView(0, 1, 1)).toBe("assistant");
    expect(stepFromView(0, 1, -1)).toBe("assistant");
    expect(enterView(1, 1)).toBe(0);
    expect(enterView(1, -1)).toBe(0);
  });
  it("a full cycle of three areas visits each once", () => {
    const seen: (number | "assistant")[] = [];
    let at: number | "assistant" = enterView(3, 1);
    for (let i = 0; i < 4; i++) {
      seen.push(at);
      at = at === "assistant" ? enterView(3, 1) : stepFromView(at, 3, 1);
    }
    expect(seen).toEqual([0, 1, 2, "assistant"]);
  });
});
