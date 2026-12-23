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
    const eventsNoCount = cols("Last Seen", "Reason", "Object", "Message");
    expect(named(eventsNoCount, defaultCols(eventsNoCount, false))).toEqual(["Last Seen", "Reason", "Object", "Message"]);
    const eventsWithCount = cols("Last Seen", "Reason", "Object", "Count", "Message");
    expect(named(eventsWithCount, defaultCols(eventsWithCount, false))).toEqual(["Last Seen", "Reason", "Object", "Count", "Message"]);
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
  it("caps MESSAGE width, breaks unknown-column ties by index, and handles missing widths/cols", () => {
    const ev = cols("Last Seen", "Message", "ExtraA", "ExtraB");
    expect(named(ev, narrowCols(ev, [0, 1, 2, 3], [8, 80, 10, 10], 55))).toEqual(["Last Seen", "Message", "ExtraA"]);
    expect(narrowCols(cols("Name"), [0, 99], [40], 20)).toEqual([0]);
    // A traffic row without its target says nothing.
    const tr = cols("FROM", "TO", "RPS", "FAILED");
    expect(named(tr, narrowCols(tr, [0, 1, 2, 3], [26, 26, 5, 10], 45))).toEqual(["FROM", "TO"]);
  });
  it("drops low-priority %CPU/%MEM columns on 1024px-class frames when natural widths overflow by >25%", () => {
    const rich = cols("NAMESPACE", "NAME", "READY", "STATUS", "RESTARTS", "IP", "NODE", "CPU", "MEM", "%CPU/R", "%CPU/L", "%MEM/R", "%MEM/L", "AGE");
    const w = [14, 34, 6, 16, 14, 15, 18, 6, 6, 6, 6, 6, 6, 5]; // sum + gaps = 158 + 42 = 200ch > 125*1.25
    const idxs = rich.map((_, i) => i);
    const kept = named(rich, narrowCols(rich, idxs, w, 125));
    expect(kept).toContain("NAME");
    expect(kept).toContain("IP");
    expect(kept).not.toContain("%CPU/R");
    expect(kept).not.toContain("%MEM/L");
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
