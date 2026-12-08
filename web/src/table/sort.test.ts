import { describe, expect, it } from "vitest";
import type { Row, TableFrame } from "../ws/protocol";
import { TableData } from "./data";
import { naturalCompare, parseAge, parseSort, sortParam, sortValue, toggleSort } from "./sort";
import { rowState, stateCols } from "./status";

const cols: TableFrame = {
  id: "1",
  t: "cols",
  cols: [
    { name: "Name", priority: 0 },
    { name: "Status", priority: 0 },
    { name: "Restarts", priority: 0 },
    { name: "Age", priority: 0 },
  ],
};
const row = (uid: string, name: string, status: string, restarts: string, age: string, ns = "default"): Row => ({
  uid,
  ns,
  name,
  cells: [name, status, restarts, age],
});
const names = (d: TableData) => d.order.map((u) => d.rows.get(u)!.name);

function table() {
  const d = new TableData();
  d.apply(cols);
  d.apply({
    id: "1",
    t: "rows",
    rows: [row("a", "web", "Running", "0", "3d"), row("b", "api", "Pending", "12", "45s"), row("c", "db", "Error", "3 (5m ago)", "2h")],
  });
  return d;
}

describe("parseAge / sortValue", () => {
  it.each([
    ["45s", 45],
    ["5m30s", 330],
    ["2h", 7200],
    ["3d4h", 3 * 86400 + 4 * 3600],
    ["2y30d", 2 * 365 * 86400 + 30 * 86400],
  ])("%s = %d s", (s, n) => {
    expect(parseAge(s)).toBe(n);
  });
  it("unknown ages sort last", () => {
    expect(parseAge("<unknown>")).toBe(Infinity);
    expect(parseAge("")).toBe(Infinity);
  });
  it("numeric restarts and ready ratios", () => {
    expect(sortValue("RESTARTS", "3 (5m ago)")).toBe(3);
    expect(sortValue("READY", "1/2")).toBe(0.5);
    expect(sortValue("NAME", "Web")).toBe("web");
  });
  it("restarts with no number sort first, ready with no ratio as text, 0/0 as zero", () => {
    expect(sortValue("COUNT", "-")).toBe(-1);
    expect(sortValue("READY", "0/0")).toBe(0);
    expect(sortValue("READY", "n/a")).toBe("n/a");
  });
  it("toggleSort reverses on the same column", () => {
    expect(toggleSort({ col: "", desc: false }, "AGE")).toEqual({ col: "AGE", desc: false });
    expect(toggleSort({ col: "AGE", desc: false }, "AGE")).toEqual({ col: "AGE", desc: true });
    expect(toggleSort({ col: "AGE", desc: true }, "NAME")).toEqual({ col: "NAME", desc: false });
  });
});

describe("TableData sorting", () => {
  it("defaults to namespace/name", () => {
    expect(names(table())).toEqual(["api", "db", "web"]);
  });
  it("sorts by age, then reverses", () => {
    const d = table();
    expect(d.setSort({ col: "AGE", desc: false })).toBe(true);
    expect(names(d)).toEqual(["api", "db", "web"]);
    d.setSort({ col: "AGE", desc: true });
    expect(names(d)).toEqual(["web", "db", "api"]);
  });
  it("sorts by status and restarts (case-insensitive column names)", () => {
    const d = table();
    d.setSort({ col: "STATUS", desc: false });
    expect(names(d)).toEqual(["db", "api", "web"]);
    d.setSort({ col: "RESTARTS", desc: true });
    expect(names(d)).toEqual(["api", "db", "web"]);
  });
  it("name descending", () => {
    const d = table();
    d.setSort({ col: "NAME", desc: true });
    expect(names(d)).toEqual(["web", "db", "api"]);
  });
  it("keeps the order on diffs: inserts and repositions updated rows", () => {
    const d = table();
    d.setSort({ col: "AGE", desc: false });
    d.apply({ id: "1", t: "diff", add: [row("d", "new", "Pending", "0", "1s")] });
    expect(names(d)).toEqual(["new", "api", "db", "web"]);
    const ch = d.apply({ id: "1", t: "diff", upd: [row("b", "api", "Running", "12", "9d")] });
    expect(names(d)).toEqual(["new", "db", "web", "api"]);
    expect(ch.flash).toEqual([["b", "mod"]]);
  });
  it.each([false, true])("places a change of many rows as a full sort would (desc %s)", (desc) => {
    const make = (i: number, k: number) => row("u" + i, "pod-" + i, "Running", String((i * k) % 97), "1d");
    const many = (n: number, k: number, from = 0) => Array.from({ length: n }, (_, i) => make(from + i, k));
    const d = new TableData();
    d.apply(cols);
    d.apply({ id: "1", t: "rows", rows: many(300, 7) });
    d.setSort({ col: "RESTARTS", desc });
    // u5 is updated and deleted by the same frame; "nope" was never there.
    const ch = d.apply({ id: "1", t: "diff", add: many(20, 3, 300), upd: many(200, 13), del: ["u5", "u250", "nope"] });
    expect(ch.order).toBe(true);
    expect(ch.removed).toEqual(["u5", "u250"]);
    expect(d.order).toHaveLength(318);
    const full = new TableData();
    full.apply(cols);
    full.setSort(d.sort);
    full.apply({ id: "1", t: "rows", rows: [...d.rows.values()] });
    expect(d.order).toEqual(full.order);
  });
  it("moves a row that a later page replaces", () => {
    const d = table();
    d.apply({ id: "1", t: "rows", rows: [row("a", "aaa", "Running", "0", "3d")] });
    expect(names(d)).toEqual(["aaa", "api", "db"]);
  });
  it("sorts names naturally (node-2 before node-10), by default and by NAME", () => {
    const d = new TableData();
    d.apply(cols);
    const ns = ["node-10", "node-2", "node-1", "node-02x", "node-100", "Node-3"];
    d.apply({ id: "1", t: "rows", rows: ns.map((n, i) => row(String(i), n, "Ready", "0", "1d")) });
    expect(names(d)).toEqual(["Node-3", "node-1", "node-2", "node-02x", "node-10", "node-100"]);
    d.setSort({ col: "NAME", desc: false });
    expect(names(d)).toEqual(["node-1", "node-2", "node-02x", "Node-3", "node-10", "node-100"]);
  });
  it("naturalCompare", () => {
    expect(naturalCompare("a2", "a10")).toBe(-1);
    expect(naturalCompare("a10", "a2")).toBe(1);
    expect(naturalCompare("a01", "a1")).not.toBe(0);
    // same value, different zero padding: the plain string order decides, both ways
    expect(naturalCompare("a01", "a1")).toBe(-1);
    expect(naturalCompare("a1", "a01")).toBe(1);
    expect(naturalCompare("web-7f6b-x", "web-7f6b-x")).toBe(0);
    expect(naturalCompare("x99999999999999999999", "x100000000000000000000")).toBe(-1);
    expect(naturalCompare("abc", "abcd")).toBe(-1);
  });
  it("rejects an unknown column", () => {
    const d = table();
    expect(d.setSort({ col: "NODE", desc: false })).toBe(false);
    expect(names(d)).toEqual(["api", "db", "web"]);
  });
  it("prepends NAMESPACE in the all-namespaces view", () => {
    const d = new TableData(true);
    d.apply(cols);
    d.apply({ id: "1", t: "rows", rows: [row("a", "web", "Running", "0", "1d", "zz"), row("b", "web", "Running", "0", "1d", "aa")] });
    expect(d.cols.map((c) => c.name)).toEqual(["NAMESPACE", "Name", "Status", "Restarts", "Age"]);
    expect(d.order).toEqual(["b", "a"]);
    expect(d.rows.get("a")!.cells[0]).toBe("zz");
  });
});

describe("row state colouring", () => {
  const sc = stateCols(cols.t === "cols" ? cols.cols : []);
  it.each([
    [["web", "Running", "0", "1d"], "st-ok"],
    [["web", "Pending", "0", "1d"], "st-warn"],
    [["web", "CrashLoopBackOff", "0", "1d"], "st-err"],
    [["web", "Completed", "0", "1d"], "st-done"],
    [["web", "Terminating", "0", "1d"], "st-term"],
  ])("%j -> %s", (cells, want) => {
    expect(rowState(sc, cells)).toBe(want);
  });
  it("Running but not ready is in progress; deployments by READY; events by TYPE", () => {
    const pods = stateCols([{ name: "NAME", priority: 0 }, { name: "READY", priority: 0 }, { name: "STATUS", priority: 0 }]);
    expect(rowState(pods, ["x", "1/2", "Running"])).toBe("st-warn");
    expect(rowState(pods, ["x", "2/2", "Running"])).toBe("st-ok");
    const dep = stateCols([{ name: "Name", priority: 0 }, { name: "Ready", priority: 0 }]);
    expect(rowState(dep, ["d", "0/3"])).toBe("st-warn");
    expect(rowState(dep, ["d", "3/3"])).toBe("st-ok");
    const ev = stateCols([{ name: "TYPE", priority: 0 }]);
    expect(rowState(ev, ["Warning"])).toBe("st-err");
    const jobs = stateCols([{ name: "Completions", priority: 0 }]);
    expect(rowState(jobs, ["1/1"])).toBe("st-done");
    const nodes = stateCols([{ name: "Status", priority: 0 }]);
    expect(rowState(nodes, ["NotReady"])).toBe("st-err");
    expect(rowState(nodes, ["Ready"])).toBe("st-ok");
  });
});

describe("CPU and MEM order", () => {
  it("compares figures, and keeps rows without one last in both directions", () => {
    const d = new TableData();
    d.apply({ id: "1", t: "cols", cols: [{ name: "Name", priority: 0 }, { name: "CPU", priority: 0 }] });
    d.apply({ id: "1", t: "rows", rows: [["a", "n/a"], ["b", 9], ["c", 120]].map(([n, c]) => ({ uid: n as string, ns: "d", name: n as string, cells: [n, c] })) });
    expect(d.hasUsage("CPU")).toBe(true);
    d.setSort({ col: "CPU", desc: true });
    expect(d.order).toEqual(["c", "b", "a"]);
    d.setSort({ col: "CPU", desc: false });
    expect(d.order).toEqual(["b", "c", "a"]);
    d.apply({ id: "1", t: "diff", upd: [{ uid: "a", ns: "d", name: "a", cells: ["a", 1] }, { uid: "c", ns: "d", name: "c", cells: ["c", "n/a"] }] });
    expect(d.order).toEqual(["a", "b", "c"]);

    // hasUsage returns false when no row has a numeric value
    const d2 = new TableData();
    d2.apply({ id: "1", t: "cols", cols: [{ name: "Name", priority: 0 }, { name: "CPU", priority: 0 }] });
    d2.apply({ id: "1", t: "rows", rows: [{ uid: "a", ns: "d", name: "a", cells: ["a", "n/a"] }] });
    expect(d2.hasUsage("CPU")).toBe(false);
    expect(d2.hasUsage("MEM")).toBe(false);
  });

  it("formats and parses sort params", () => {
    expect(sortParam({ col: "", desc: false })).toBe("");
    expect(sortParam({ col: "AGE", desc: false })).toBe("AGE");
    expect(sortParam({ col: "AGE", desc: true })).toBe("-AGE");
    expect(parseSort("")).toEqual({ col: "", desc: false });
    expect(parseSort("AGE")).toEqual({ col: "AGE", desc: false });
    expect(parseSort("-AGE")).toEqual({ col: "AGE", desc: true });
    expect(parseSort("-")).toEqual({ col: "", desc: false });
  });
});

describe("setNumericCols", () => {
  it("sorts the named columns by their figures, not as text, and clears with an empty list", async () => {
    const { setNumericCols } = await import("./sort");
    setNumericCols(["SIZE"]);
    expect(sortValue("SIZE", "12.5")).toBe(12.5);
    expect(sortValue("SIZE", "9")).toBeLessThan(sortValue("SIZE", "12.5") as number);
    setNumericCols([]);
    expect(sortValue("SIZE", "12.5")).toBe("12.5");
  });
});
