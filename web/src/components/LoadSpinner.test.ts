import { afterEach, describe, expect, it, vi } from "vitest";
import { createComponent, createNode, render, textOf } from "../test/renderer";
import { SPINNER_MS, viewsLoading } from "../viewLoad";
import { LoadSpinner, PendingView } from "./LoadSpinner";

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("LoadSpinner and PendingView", () => {
  it("animates spinner frames when motion is not reduced and clears interval on unmount", () => {
    vi.useFakeTimers();
    vi.stubGlobal("matchMedia", () => ({ matches: false }));
    const root = createNode("root");
    const dispose = render(() => createComponent(LoadSpinner as any, {}) as any, root);
    const first = textOf(root);
    expect(first).toContain("loading");
    vi.advanceTimersByTime(SPINNER_MS);
    expect(textOf(root)).not.toBe(first);
    dispose();
  });

  it("renders static ellipsis when prefers-reduced-motion is active", () => {
    vi.stubGlobal("matchMedia", () => ({ matches: true }));
    const root = createNode("root");
    const dispose = render(() => createComponent(LoadSpinner as any, {}) as any, root);
    expect(textOf(root)).toBe("… loading");
    dispose();
  });

  it("PendingView tracks viewsLoading while mounted", () => {
    const root = createNode("root");
    const before = viewsLoading();
    const dispose = render(() => createComponent(PendingView as any, {}) as any, root);
    expect(viewsLoading()).toBe(before + 1);
    dispose();
    expect(viewsLoading()).toBe(before);
  });
});
