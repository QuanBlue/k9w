import { describe, expect, it, vi } from "vitest";
import { ARM_MS, shownTracker } from "./guard";

describe("confirm guard", () => {
  it("a card cannot be confirmed before it was seen, nor in the first 700 ms", () => {
    let t = 10_000;
    const g = shownTracker(() => t);
    expect(ARM_MS).toBe(700);
    expect(g.allowed("a", false)).toBe(false); // never shown
    g.see("a");
    expect(g.allowed("a", false)).toBe(false);
    t += 699;
    expect(g.allowed("a", false)).toBe(false);
    expect(g.waitMs("a")).toBe(1);
    t += 1;
    expect(g.allowed("a", false)).toBe(true);
    expect(g.waitMs("a")).toBe(0);
  });

  it("a repeating key never confirms, however old the card is", () => {
    let t = 0;
    const g = shownTracker(() => t);
    g.see("a");
    t += 60_000;
    expect(g.allowed("a", true)).toBe(false);
    expect(g.allowed("a", false)).toBe(true);
  });

  it("only the first sighting counts; each card has its own clock", () => {
    let t = 0;
    const g = shownTracker(() => t);
    g.see("a");
    t += 600;
    g.see("a"); // shown again (a re-render, the panel toggled): the clock is not restarted
    g.see("b");
    t += 100;
    expect(g.allowed("a", false)).toBe(true);
    expect(g.allowed("b", false)).toBe(false);
    t += 600;
    expect(g.allowed("b", false)).toBe(true);
  });
});

describe("the default clock", () => {
  it("does not follow a time of day that is set back", async () => {
    vi.useFakeTimers();
    try {
      const t = shownTracker();
      t.see("a");
      vi.advanceTimersByTime(ARM_MS);
      vi.setSystemTime(Date.now() - 60_000);
      expect(t.allowed("a", false)).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });
});
