import { describe, expect, it } from "vitest";
import { LoadCounter, retainable, spinnerAt, SPINNER } from "./viewLoad";

describe("spinner", () => {
  it("turns through the frames and wraps", () => {
    expect(spinnerAt(0)).toBe(SPINNER[0]);
    expect(spinnerAt(80)).toBe(SPINNER[1]);
    expect(spinnerAt(80 * SPINNER.length)).toBe(SPINNER[0]);
    expect(spinnerAt(-5)).toBe(SPINNER[0]);
  });
});

describe("load counter", () => {
  it("counts each view once and reports changes", () => {
    const c = new LoadCounter();
    const a = Symbol("a");
    const b = Symbol("b");
    expect(c.set(a, true)).toBe(true);
    expect(c.set(a, true)).toBe(false);
    expect(c.set(b, true)).toBe(true);
    expect(c.count).toBe(2);
    expect(c.set(a, false)).toBe(true);
    expect(c.set(a, false)).toBe(false);
    expect(c.count).toBe(1);
  });
  it("keeps the old screen only for views that can be copied", () => {
    expect(retainable("list")).toBe(true);
    expect(retainable("text")).toBe(true);
    expect(retainable("shell")).toBe(false);
    expect(retainable("logs")).toBe(false);
    expect(retainable("loading")).toBe(false);
    expect(retainable(undefined)).toBe(false);
  });
  it("never keeps a screen that may show a Secret's values", () => {
    expect(retainable("text", "decode")).toBe(false);
    expect(retainable("edit", "edit")).toBe(false);
    expect(retainable("text", "values")).toBe(false);
    expect(retainable("text", "yaml")).toBe(true);
  });
});
