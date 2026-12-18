import { describe, expect, it } from "vitest";
import type { Row, TableFrame } from "../ws/protocol";
import { parseFrame } from "../ws/protocol";
import { maxColCh, TableData } from "./data";

const cols: TableFrame = {
  id: "1",
  t: "cols",
  cols: [
    { name: "NAME", priority: 0 },
    { name: "STATUS", priority: 0 },
  ],
};
const row = (uid: string, name: string, status = "Running", ns = "default"): Row => ({ uid, ns, name, cells: [name, status] });
const names = (d: TableData) => d.order.map((u) => d.rows.get(u)!.name);

describe("TableData: rows paging", () => {
  it("accumulates pages, stays loading while more is true, sorts by name", () => {
    const d = new TableData();
    d.apply(cols);
    expect(d.loading).toBe(true);
    let ch = d.apply({ id: "1", t: "rows", rows: [row("c", "pod-c"), row("a", "pod-a")], more: true });
    expect(d.loading).toBe(true);
    expect(ch.order).toBe(true);
    expect(names(d)).toEqual(["pod-a", "pod-c"]);
    ch = d.apply({ id: "1", t: "rows", rows: [row("b", "pod-b")] });
    expect(d.loading).toBe(false);
    expect(names(d)).toEqual(["pod-a", "pod-b", "pod-c"]);
    expect(ch.updated).toEqual(["b"]);
  });

  it("treats more:false like an absent more", () => {
    const d = new TableData();
    d.apply(cols);
    d.apply({ id: "1", t: "rows", rows: [row("a", "a")], more: false });
    expect(d.loading).toBe(false);
  });

  it("an empty list still ends loading", () => {
    const d = new TableData();
    d.apply(cols);
    const ch = d.apply({ id: "1", t: "rows", rows: [] });
    expect(d.loading).toBe(false);
    expect(d.order).toEqual([]);
    expect(ch.order).toBe(true);
  });

  it("sorts by namespace before name", () => {
    const d = new TableData();
    d.apply(cols);
    d.apply({ id: "1", t: "rows", rows: [row("1", "a", "Running", "zz"), row("2", "z", "Running", "aa")] });
    expect(d.order).toEqual(["2", "1"]);
  });
});

describe("TableData: odds and ends", () => {
  it("a page repeating an unchanged row keeps its place", () => {
    const d = new TableData();
    d.apply(cols);
    d.apply({ id: "1", t: "rows", rows: [row("a", "a"), row("b", "b")], more: true });
    const ch = d.apply({ id: "1", t: "rows", rows: [row("a", "a")] });
    expect(ch.updated).toEqual(["a"]);
    expect(names(d)).toEqual(["a", "b"]);
  });
  it("rows with no figure keep name order among themselves, after the others", () => {
    const d = new TableData();
    d.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }, { name: "CPU", priority: 0 }] });
    d.apply({ id: "1", t: "rows", rows: [{ uid: "c", ns: "d", name: "c", cells: ["c", "n/a"] }, { uid: "a", ns: "d", name: "a", cells: ["a", "n/a"] }, { uid: "b", ns: "d", name: "b", cells: ["b", "5m"] }] });
    d.setSort({ col: "CPU", desc: false });
    expect(names(d)).toEqual(["b", "a", "c"]);
  });
  it("the default order reversed is by name, descending", () => {
    const d = new TableData();
    d.apply(cols);
    d.apply({ id: "1", t: "rows", rows: [row("a", "a"), row("c", "c"), row("b", "b")] });
    d.setSort({ col: "", desc: true });
    expect(names(d)).toEqual(["c", "b", "a"]);
  });
  it("keeps the reason of an error frame, and fields of an unknown row are empty", () => {
    const d = new TableData();
    d.apply(cols);
    d.apply({ id: "1", t: "err", code: 403, message: "no", reason: "rbac" } as TableFrame);
    expect(d.error).toEqual({ code: 403, message: "no", reason: "rbac" });
    expect(d.fields("nope")).toBe("");
  });
});

describe("TableData: snapshot replace", () => {
  it("a repeated cols frame drops all rows and restarts loading", () => {
    const d = new TableData();
    d.apply(cols);
    d.apply({ id: "1", t: "rows", rows: [row("a", "a"), row("b", "b")] });
    const ch = d.apply({ ...cols, cols: [{ name: "NAME", priority: 0 }] });
    expect(ch.reset).toBe(true);
    expect(d.order).toEqual([]);
    expect(d.rows.size).toBe(0);
    expect(d.loading).toBe(true);
    expect(d.cols).toHaveLength(1);
    d.apply({ id: "1", t: "rows", rows: [row("c", "c")] });
    expect(names(d)).toEqual(["c"]);
  });

  it("clears a previous error", () => {
    const d = new TableData();
    d.apply({ id: "1", t: "err", code: 500, message: "boom" });
    expect(d.error).toEqual({ code: 500, message: "boom" });
    d.apply(cols);
    expect(d.error).toBeNull();
  });
});

describe("TableData: diff", () => {
  const seeded = () => {
    const d = new TableData();
    d.apply(cols);
    d.apply({ id: "1", t: "rows", rows: [row("a", "a"), row("c", "c"), row("e", "e")] });
    return d;
  };

  it("upd replaces the row without touching order", () => {
    const d = seeded();
    const before = [...d.order];
    const ch = d.apply({ id: "1", t: "diff", upd: [row("c", "c", "CrashLoopBackOff")] });
    expect(ch.order).toBe(false);
    expect(ch.updated).toEqual(["c"]);
    expect(ch.removed).toEqual([]);
    expect(d.order).toEqual(before);
    expect(d.rows.get("c")!.cells[1]).toBe("CrashLoopBackOff");
  });

  it("add inserts in sorted position", () => {
    const d = seeded();
    const ch = d.apply({ id: "1", t: "diff", add: [row("d", "d"), row("0", "0")] });
    expect(ch.order).toBe(true);
    expect(names(d)).toEqual(["0", "a", "c", "d", "e"]);
  });

  it("del removes by uid and ignores unknown uids", () => {
    const d = seeded();
    const ch = d.apply({ id: "1", t: "diff", del: ["c", "nope"] });
    expect(ch.removed).toEqual(["c"]);
    expect(names(d)).toEqual(["a", "e"]);
    expect(d.text.has("c")).toBe(false);
  });

  it("upd of an unknown uid behaves as add; add of a known uid as upd", () => {
    const d = seeded();
    d.apply({ id: "1", t: "diff", upd: [row("b", "b")] });
    expect(names(d)).toEqual(["a", "b", "c", "e"]);
    const ch = d.apply({ id: "1", t: "diff", add: [row("b", "b", "Pending")] });
    expect(ch.order).toBe(false);
    expect(d.order).toHaveLength(4);
  });

  it("handles a diff with all arrays omitted", () => {
    const d = seeded();
    const ch = d.apply({ id: "1", t: "diff" });
    expect(ch).toMatchObject({ order: false, updated: [], removed: [] });
  });

  it("tracks column widths in characters", () => {
    const d = seeded();
    expect(d.widths).toEqual([4, 7]);
    const ch = d.apply({ id: "1", t: "diff", upd: [row("a", "a", "ImagePullBackOff")] });
    expect(ch.widths).toBe(true);
    expect(d.widths[1]).toBe("ImagePullBackOff".length);
  });

  it("lets an image column grow wider than the others, so the name and tag stay visible", () => {
    expect(maxColCh({ name: "IMAGE", priority: 0 })).toBe(96);
    expect(maxColCh({ name: "Images", priority: 0 })).toBe(96);
    expect(maxColCh({ name: "MESSAGE", priority: 0 })).toBe(48);
    expect(maxColCh(undefined)).toBe(48);
  });
});

describe("TableData: server ageMs offset", () => {
  const ageCols: TableFrame = {
    id: "1",
    t: "cols",
    cols: [
      { name: "NAME", priority: 0 },
      { name: "AGE", priority: 0 },
    ],
  };

  it("shifts row receivedAt by frame and row ageMs, ignores invalid values, and grows AGE width", () => {
    const d = new TableData();
    d.apply(ageCols);
    const before = Date.now();
    d.apply({
      id: "1",
      t: "rows",
      ageMs: 5_000,
      rows: [
        { uid: "a", ns: "d", name: "a", cells: ["a", "5s"], ageMs: 300_000 },
        { uid: "b", ns: "d", name: "b", cells: ["b", "10s"], ageMs: -100 },
        { uid: "c", ns: "d", name: "c", cells: ["c", "20s"], ageMs: Number.NaN },
      ],
    });
    const after = Date.now();
    expect(d.at.get("a")!).toBeGreaterThanOrEqual(before - 305_000);
    expect(d.at.get("a")!).toBeLessThanOrEqual(after - 305_000);
    // Negative / NaN row ageMs is clamped to 0; frame ageMs still applies.
    expect(d.at.get("b")!).toBeGreaterThanOrEqual(before - 5_000);
    expect(d.at.get("b")!).toBeLessThanOrEqual(after - 5_000);
    expect(d.at.get("c")!).toBeGreaterThanOrEqual(before - 5_000);
    // "5s" + 305 s -> "5m10s" (5 chars) grows the AGE column past header width 3.
    expect(d.widths[1]).toBe("5m10s".length);

    // diff upd with row + frame ageMs preserves the offset (metrics poll / held frame).
    const beforeDiff = Date.now();
    d.apply({
      id: "1",
      t: "diff",
      ageMs: 7_000,
      upd: [{ uid: "a", ns: "d", name: "a", cells: ["a", "5s"], ageMs: 780_000 }],
    });
    const afterDiff = Date.now();
    expect(d.at.get("a")!).toBeGreaterThanOrEqual(beforeDiff - 787_000);
    expect(d.at.get("a")!).toBeLessThanOrEqual(afterDiff - 787_000);
  });

  it("sorts AGE by true creation time when rows carry different ageMs", () => {
    const d = new TableData();
    d.apply(ageCols);
    d.apply({
      id: "1",
      t: "rows",
      rows: [
        // 30s + 13m = 13m30s old (oldest)
        { uid: "old", ns: "d", name: "old", cells: ["old", "30s"], ageMs: 13 * 60_000 },
        // 5m + 0 = 5m old (middle)
        { uid: "mid", ns: "d", name: "mid", cells: ["mid", "5m"] },
        // 45s + 0 = 45s old (newest)
        { uid: "new", ns: "d", name: "new", cells: ["new", "45s"] },
        { uid: "unk", ns: "d", name: "unk", cells: ["unk", "<unknown>"], ageMs: 60_000 },
      ],
    });
    d.setSort({ col: "AGE", desc: false });
    expect(names(d)).toEqual(["new", "mid", "old", "unk"]);
    d.setSort({ col: "AGE", desc: true });
    expect(names(d)).toEqual(["unk", "old", "mid", "new"]);
  });
});

describe("parseFrame", () => {
  it("parses table frames and rejects others", () => {
    expect(parseFrame('{"id":"1","t":"rows","rows":[],"more":true}')).toMatchObject({ t: "rows", more: true });
    expect(parseFrame('{"id":"","t":"err","code":400,"message":"bad"}')).toEqual({ id: "", t: "err", code: 400, message: "bad" });
    expect(parseFrame('{"id":"2","t":"log","lines":[]}')).toEqual({ id: "2", t: "log", lines: [] });
    expect(parseFrame("not json")).toBeNull();
    expect(parseFrame('{"t":"rows","rows":[]}')).toBeNull();
    expect(parseFrame('{"id":"1","t":"cols"}')).toBeNull();
  });
});

describe("TableData: a tree keeps its members under their parent when sorted", () => {
  const tcols: TableFrame = { id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }, { name: "STATUS", priority: 0 }] };
  // cells carry fold marks and counts; sortText has the plain names
  const g = (n: string, i: number, status: string): Row => ({ uid: `g:${n}`, ns: "", name: `${String(i).padStart(4, "0")}.00000`, cells: [`▾ ${n} (2)`, status], sortText: { 0: n } });
  const m = (grp: string, gi: number, n: string, k: number, status: string): Row => ({
    uid: `u:${grp}/${n}`,
    ns: "",
    name: `${String(gi).padStart(4, "0")}.${String(k).padStart(5, "0")}`,
    cells: [n, status],
    parent: `g:${grp}`,
  });
  const rows = [g("b", 0, "Bound"), m("b", 0, "zed", 1, "Active"), m("b", 0, "amy", 2, "Disabled"), g("a", 1, "No binding"), m("a", 1, "kim", 1, "Pending 2FA")];
  const uids = (d: TableData) => d.order.join(" ");
  const load = () => {
    const d = new TableData();
    d.apply(tcols);
    d.apply({ id: "1", t: "rows", rows });
    return d;
  };
  it("sorts groups among themselves and members within a group, by name", () => {
    const d = load();
    expect(uids(d)).toBe("g:b u:b/zed u:b/amy g:a u:a/kim"); // the given order
    d.setSort({ col: "NAME", desc: false });
    expect(uids(d)).toBe("g:a u:a/kim g:b u:b/amy u:b/zed");
    d.setSort({ col: "NAME", desc: true });
    expect(uids(d)).toBe("g:b u:b/zed u:b/amy g:a u:a/kim");
  });
  it("a parent sorts before its member whichever comes first", () => {
    for (const given of [[m("a", 1, "kim", 1, "Pending 2FA"), g("a", 1, "No binding")], [g("a", 1, "No binding"), m("a", 1, "kim", 1, "Pending 2FA")]]) {
      const d = new TableData();
      d.apply(tcols);
      d.apply({ id: "1", t: "rows", rows: given });
      for (const desc of [false, true]) {
        d.setSort({ col: "STATUS", desc });
        expect(uids(d)).toBe("g:a u:a/kim");
      }
    }
  });
  it("by another column, members stay under their group", () => {
    const d = load();
    d.setSort({ col: "STATUS", desc: false });
    expect(uids(d)).toBe("g:b u:b/zed u:b/amy g:a u:a/kim"); // Bound < No binding; Active < Disabled
    d.setSort({ col: "STATUS", desc: true });
    expect(uids(d)).toBe("g:a u:a/kim g:b u:b/amy u:b/zed");
  });
});
