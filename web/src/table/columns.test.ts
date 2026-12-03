import { describe, expect, it } from "vitest";
import type { Row } from "../ws/protocol";
import { defaultCols, narrowCols } from "./columns";
import { TableData } from "./data";

const cols = (...names: string[]) => names.map((n) => ({ name: n.replace("*", ""), priority: n.endsWith("*") ? 1 : 0 }));
const named = (cs: { name: string }[], idx: number[]) => idx.map((i) => cs[i]!.name);
const events = cols("Last Seen", "Type", "Reason", "Object", "Subobject*", "Message", "Count*", "Name*");

describe("defaultCols", () => {
  it("shows COUNT of events before MESSAGE", () => {
    expect(named(events, defaultCols(events, false))).toEqual(["Last Seen", "Type", "Reason", "Object", "Count", "Message"]);
    expect(defaultCols(events, true)).toHaveLength(8);
    const pods = cols("Name", "Ready", "IP*");
    expect(named(pods, defaultCols(pods, false))).toEqual(["Name", "Ready"]);
  });
});

describe("narrowCols", () => {
  const pods = cols("NAMESPACE", "Name", "Ready", "Status", "Restarts", "CPU", "Age");
  const widths = [12, 40, 5, 17, 8, 6, 4];
  const all = pods.map((_, i) => i);
  it("keeps NAME, STATUS and READY on a phone", () => {
    expect(named(pods, narrowCols(pods, all, widths, 50))).toEqual(["Name", "Ready", "Status"]);
    expect(named(pods, narrowCols(pods, all, widths, 20))).toEqual(["Name", "Ready", "Status"]);
    expect(named(pods, narrowCols(pods, all, widths, 80))).toEqual(["NAMESPACE", "Name", "Ready", "Status", "Age"]);
  });
  it("leaves a wide, fitting or unmeasured frame alone", () => {
    expect(narrowCols(pods, all, widths, 200)).toBe(all);
    expect(narrowCols(pods, all, widths, 0)).toBe(all);
  });
});

describe("events order", () => {
  const row = (uid: string, name: string, seen: string, count: number): Row => ({ uid, ns: "d", name, cells: [seen, "Normal", "R", "pod/" + name, "", "m", count, name] });
  it("is newest first by default, whatever the names", () => {
    const t = new TableData();
    t.apply({ id: "", t: "cols", cols: events });
    t.apply({ id: "", t: "rows", rows: [row("u1", "a", "10m", 1), row("u2", "b", "5s", 3), row("u3", "c", "2m", 1)] });
    expect(t.order).toEqual(["u2", "u3", "u1"]);
    t.setSort({ col: "NAME", desc: false });
    expect(t.order).toEqual(["u1", "u2", "u3"]);
    t.setSort({ col: "", desc: false });
    expect(t.order).toEqual(["u2", "u3", "u1"]);
  });
});
