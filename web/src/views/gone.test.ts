import { describe, expect, it } from "vitest";
import { goneTracker } from "./gone";

const row = (uid: string) => ({ uid, ns: "default", name: "a", cells: [] });
const cols = { id: "1", t: "cols", cols: [] } as const;

describe("goneTracker", () => {
  it("reports a delete and a replacement of the object it saw", () => {
    const t = goneTracker();
    expect(t({ ...cols, cols: [] })).toBe("");
    expect(t({ id: "1", t: "rows", rows: [row("u1")] })).toBe("");
    expect(t({ id: "1", t: "diff", upd: [row("u1")] })).toBe("");
    expect(t({ id: "1", t: "err", code: 500, message: "x" })).toBe("");
    expect(t({ id: "1", t: "diff", del: ["u1"] })).toBe("deleted");
    expect(t({ id: "1", t: "diff", add: [row("u2")] })).toBe("replaced");
  });
  it("sees a delete that happened while disconnected", () => {
    const t = goneTracker();
    t({ id: "1", t: "rows", rows: [row("u1")] });
    expect(t({ ...cols, cols: [] })).toBe("");
    expect(t({ id: "1", t: "rows", rows: [] })).toBe("deleted");
  });
  it("says nothing about an object it never saw, nor on a partial list", () => {
    const t = goneTracker();
    expect(t({ id: "1", t: "rows", rows: [] })).toBe("");
    expect(t({ id: "1", t: "diff", del: ["zz"] })).toBe("");
    const p = goneTracker();
    expect(p({ id: "1", t: "rows", rows: [], more: true })).toBe("");
  });
});
