import { describe, expect, it } from "vitest";
import { LogBuffer } from "./buffer";

describe("log buffer regex filter", () => {
  it("anchors at the line and at the prefix", () => {
    const b = new LogBuffer(10);
    b.push(["2026-01-01T00:00:00Z ERROR boom", "2026-01-01T00:00:01Z no error"], { text: "app", colour: 0 });
    b.setFilter("^error");
    expect(b.length).toBe(1);
    b.setFilter("^app$");
    expect(b.length).toBe(2);
    b.setMatchTags(false);
    expect(b.length).toBe(0);
  });
});
