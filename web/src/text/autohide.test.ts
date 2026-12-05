import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { hideWhenIdle } from "./autohide";

function fakeDoc() {
  const target = new EventTarget();
  return Object.assign(target, { visibilityState: "visible" as DocumentVisibilityState });
}

describe("hideWhenIdle", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("hides after the time without input, and input starts the time over", () => {
    const doc = fakeDoc();
    const hide = vi.fn();
    hideWhenIdle(hide, doc, 1000);
    vi.advanceTimersByTime(900);
    doc.dispatchEvent(new Event("keydown"));
    vi.advanceTimersByTime(900);
    expect(hide).not.toHaveBeenCalled();
    vi.advanceTimersByTime(100);
    expect(hide).toHaveBeenCalledTimes(1);
    doc.dispatchEvent(new Event("keydown"));
    vi.advanceTimersByTime(5000);
    expect(hide).toHaveBeenCalledTimes(1);
  });

  it("hides at once when the tab is hidden, but ignores visible visibilitychange", () => {
    const doc = fakeDoc();
    const hide = vi.fn();
    hideWhenIdle(hide, doc, 1000);
    doc.dispatchEvent(new Event("visibilitychange"));
    expect(hide).not.toHaveBeenCalled();
    doc.visibilityState = "hidden";
    doc.dispatchEvent(new Event("visibilitychange"));
    expect(hide).toHaveBeenCalledTimes(1);
  });

  it("does nothing once cancelled", () => {
    const hide = vi.fn();
    hideWhenIdle(hide, fakeDoc(), 1000)();
    vi.advanceTimersByTime(5000);
    expect(hide).not.toHaveBeenCalled();
  });
});
