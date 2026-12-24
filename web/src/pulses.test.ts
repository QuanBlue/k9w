import { beforeEach, describe, expect, it } from "vitest";
import { addSample, bars, classifier, clearHistories, countSummary, currentPulseRange, formatSpan, gridColumns, historyKey, historyOf, mergeServerCounts, moveTile, nextPulseRange, nsChoices, SAMPLES, setCurrentPulseRange, stepTile, Tally, TILES, usageBars, usageSlots, usageSummary } from "./pulses";
import type { Col, Row, TableFrame } from "./ws/protocol";

const cols = (...names: string[]): Col[] => names.map((name) => ({ name, priority: 0 }));
const row = (uid: string, ...cells: unknown[]): Row => ({ uid, ns: "default", name: uid, cells });

describe("classifier", () => {
  it("judges Deployments and StatefulSets by READY x/y", () => {
    const j = classifier("ready", cols("NAME", "READY"));
    expect(j(["a", "2/2"])).toBe("ok");
    expect(j(["a", "1/3"])).toBe("bad");
    expect(j(["a", "0/0"])).toBe("ok"); // scaled to zero
  });
  it("judges DaemonSets and ReplicaSets by READY against DESIRED", () => {
    const j = classifier("ready", cols("NAME", "DESIRED", "CURRENT", "READY"));
    expect(j(["a", 3, 3, 3])).toBe("ok");
    expect(j(["a", "3", "3", "2"])).toBe("bad");
  });
  it("treats a table without READY as ok", () => {
    expect(classifier("ready", cols("NAME"))(["a"])).toBe("ok");
  });
  it("judges pods by the row state of the list", () => {
    const j = classifier("pod", cols("NAME", "READY", "STATUS"));
    expect(j(["a", "1/1", "Running"])).toBe("ok");
    expect(j(["a", "0/1", "Completed"])).toBe("ok");
    expect(j(["a", "0/1", "Running"])).toBe("bad");
    expect(j(["a", "0/1", "Pending"])).toBe("bad");
    expect(j(["a", "0/1", "CrashLoopBackOff"])).toBe("bad");
  });
  it("judges jobs by failure, not by progress", () => {
    const j = classifier("job", cols("NAME", "STATUS", "COMPLETIONS"));
    expect(j(["a", "Complete", "1/1"])).toBe("ok");
    expect(j(["a", "Running", "0/1"])).toBe("ok");
    expect(j(["a", "Failed", "0/1"])).toBe("bad");
    expect(classifier("job", cols("NAME", "COMPLETIONS"))(["a", "0/1"])).toBe("ok");
  });
  it("judges volumes by phase", () => {
    const j = classifier("pv", cols("NAME", "STATUS"));
    expect(j(["a", "Bound"])).toBe("ok");
    expect(j(["a", "Available"])).toBe("ok");
    for (const s of ["Failed", "Released", "Pending"]) expect(j(["a", s])).toBe("bad");
  });
  it("judges events by type", () => {
    const j = classifier("event", cols("LAST SEEN", "TYPE", "REASON"));
    expect(j(["1m", "Normal", "Pulled"])).toBe("ok");
    expect(j(["1m", "Warning", "BackOff"])).toBe("bad");
  });
});

describe("Tally", () => {
  it("counts a snapshot over pages and ends loading with the last one", () => {
    const t = new Tally("pod");
    const frame = (f: Record<string, unknown>) => t.apply({ id: "1", ...f } as TableFrame);
    frame({ t: "cols", cols: cols("NAME", "READY", "STATUS") });
    expect(t.status).toBe("loading");
    frame({ t: "rows", rows: [row("1", "a", "1/1", "Running")], more: true });
    expect(t.status).toBe("loading");
    frame({ t: "rows", rows: [row("2", "b", "0/1", "Error")] });
    expect(t).toMatchObject({ ok: 1, bad: 1, status: "ok" });
  });
  it("follows diffs: an update moves a row between the counts, a delete drops it", () => {
    const t = new Tally("pod");
    t.apply({ id: "1", t: "cols", cols: cols("NAME", "READY", "STATUS") });
    t.apply({ id: "1", t: "rows", rows: [row("1", "a", "0/1", "Pending"), row("2", "b", "1/1", "Running")] });
    expect([t.ok, t.bad]).toEqual([1, 1]);
    t.apply({ id: "1", t: "diff", upd: [row("1", "a", "1/1", "Running")], add: [row("3", "c", "0/1", "Error")] });
    expect([t.ok, t.bad]).toEqual([2, 1]);
    t.apply({ id: "1", t: "diff", del: ["3", "nope"] });
    expect([t.ok, t.bad]).toEqual([2, 0]);
  });
  it("starts again on a new cols frame", () => {
    const t = new Tally("event");
    t.apply({ id: "1", t: "cols", cols: cols("TYPE") });
    t.apply({ id: "1", t: "rows", rows: [row("1", "Warning")] });
    t.apply({ id: "1", t: "cols", cols: cols("TYPE") });
    expect([t.ok, t.bad, t.status]).toEqual([0, 0, "loading"]);
  });
  it("reports 403 as no access and other errors as errors", () => {
    const t = new Tally("pod");
    t.apply({ id: "1", t: "err", code: 403, message: "pods is forbidden" });
    expect(t.status).toBe("noaccess");
    const u = new Tally("pod");
    u.apply({ id: "1", t: "err", code: 500, message: "boom" });
    expect(u.status).toBe("error");
  });
});

describe("samples", () => {
  beforeEach(clearHistories);
  it("keeps the newest samples per key", () => {
    const k = historyKey("default", "ns", "pods");
    for (let i = 0; i < SAMPLES + 5; i++) addSample(k, { ok: i, bad: 0 });
    const h = historyOf(k);
    expect(h).toHaveLength(SAMPLES);
    expect(h[0]!.ok).toBe(5);
    expect(h.at(-1)!.ok).toBe(SAMPLES + 4);
    expect(historyOf(historyKey("other", "ns", "pods"))).toEqual([]);
  });
  it("does not alias the tally it was given", () => {
    const k = historyKey("c", "n", "t");
    const s = { ok: 1, bad: 2 };
    addSample(k, s);
    s.ok = 9;
    expect(historyOf(k)[0]).toEqual({ ok: 1, bad: 2 });
  });
});

describe("bars", () => {
  it("scales to the tallest sample and stacks ok and bad", () => {
    const b = bars([
      { ok: 2, bad: 0 },
      { ok: 3, bad: 1 },
    ]);
    expect(b[0]!.total).toBeCloseTo(0.5);
    expect(b[1]).toMatchObject({ total: 1, ok: 3, bad: 1 });
  });
  it("draws an empty sample as zero height without dividing by zero", () => {
    expect(bars([{ ok: 0, bad: 0 }])[0]!.total).toBe(0);
  });
  it("keeps the newest n and represents null gaps", () => {
    expect(bars([{ ok: 1, bad: 0 }, { ok: 2, bad: 0 }, { ok: 3, bad: 0 }], 2)).toHaveLength(2);
    expect(bars([{ ok: 2, bad: 0 }, null, { ok: 4, bad: 0 }])[1]).toMatchObject({ missing: true, total: 0 });
  });
});

describe("ranges and summaries", () => {
  beforeEach(clearHistories);
  it("cycles ranges and remembers the selection", () => {
    expect(currentPulseRange()).toBe("20m");
    expect(nextPulseRange("20m")).toBe("1h");
    expect(nextPulseRange("1h")).toBe("6h");
    expect(nextPulseRange("6h")).toBe("24h");
    expect(nextPulseRange("24h")).toBe("20m");
    setCurrentPulseRange("6h");
    expect(currentPulseRange()).toBe("6h");
  });
  it("merges server counts with live tally and converts usage slots with gaps", () => {
    expect(mergeServerCounts(undefined, { ok: 1, bad: 0 })).toBeNull();
    expect(mergeServerCounts([], { ok: 1, bad: 0 })).toBeNull();
    expect(mergeServerCounts([[1, 0], null, [2, 1]], { ok: 3, bad: 0 })).toEqual([{ ok: 1, bad: 0 }, null, { ok: 3, bad: 0 }]);
    expect(mergeServerCounts([[1, 0]], null)).toEqual([{ ok: 1, bad: 0 }]);
    expect(usageSlots([null, 20, null, 85], 10)).toEqual([
      { pct: 20, level: "ok" },
      { pct: 0, level: "ok", missing: true },
      { pct: 85, level: "warn" },
    ]);
    expect(usageSlots([null, null], 10)).toEqual([]);
  });
  it("formats spans and tile summaries", () => {
    expect(formatSpan(30)).toBe("30s");
    expect(formatSpan(1200)).toBe("20m");
    expect(formatSpan(3600)).toBe("1h");
    expect(formatSpan(5400)).toBe("1h 30m");
    expect(countSummary([], 30)).toBe("");
    expect(countSummary(bars([{ ok: 3, bad: 0 }, { ok: 3, bad: 0 }]), 30)).toBe("last 1m: 3 ok");
    expect(countSummary(bars([{ ok: 2, bad: 0 }, { ok: 5, bad: 0 }]), 30)).toBe("last 1m: 2–5 ok");
    expect(countSummary(bars([{ ok: 2, bad: 1 }, { ok: 3, bad: 2 }]), 60, "normal / warning")).toBe("last 2m: peak 2 warning");
    expect(usageSummary([], 30)).toBe("");
    expect(usageSummary(usageSlots([14, null, 34], 10), 60)).toBe("last 3m: low 14%, high 34%");
  });
});

describe("usageBars", () => {
  it("skips unknown samples and colours by level", () => {
    const b = usageBars([null, 10, 75, 95, null]);
    expect(b.map((x) => x.level)).toEqual(["ok", "warn", "hot"]);
    expect(usageBars([null, null])).toEqual([]);
  });
  it("clamps to 0-100 and keeps the newest n", () => {
    expect(usageBars([150, -5], 5).map((x) => x.pct)).toEqual([100, 0]);
    expect(usageBars([1, 2, 3], 2).map((x) => x.pct)).toEqual([2, 3]);
  });
});

describe("tile navigation", () => {
  it("numbers the tiles 0-9 in k9s order", () => {
    expect(TILES.map((t) => t.n)).toEqual([0, 1, 2, 3, 4, 5, 6, 7, 8, 9]);
    expect(TILES[4]!.id).toBe("pods");
  });
  it("wraps Tab and Shift-Tab", () => {
    expect(stepTile(9, 1)).toBe(0);
    expect(stepTile(0, -1)).toBe(9);
    expect(stepTile(3, 1)).toBe(4);
  });
  it("moves by one or by a row and stays in the grid", () => {
    expect(moveTile(4, 0, 1, 4)).toBe(8);
    expect(moveTile(8, 0, 1, 4)).toBe(8); // nothing below
    expect(moveTile(1, 0, -1, 4)).toBe(1);
    expect(moveTile(0, -1, 0, 4)).toBe(0);
    expect(moveTile(9, 1, 0, 4)).toBe(9);
  });
  it("uses 2 to 4 columns by width", () => {
    expect([500, 800, 1400].map(gridColumns)).toEqual([2, 3, 4]);
  });
});

describe("nsChoices", () => {
  it("lists all first, then the namespaces, filtered by the query", () => {
    expect(nsChoices(["a", "kube-system"], [], "").map((c) => c.value)).toEqual(["", "a", "kube-system"]);
    expect(nsChoices(["a", "kube-system"], [], "KUBE").map((c) => c.value)).toEqual(["kube-system"]);
    expect(nsChoices(["a"], [], "al").map((c) => c.label)).toEqual(["all"]);
  });
  it("offers no row for a name that is not listed", () => {
    expect(nsChoices(["a"], [], "zz")).toEqual([]);
    expect(nsChoices(["a"], [], "a").map((c) => c.value)).toEqual(["", "a"]);
  });
  it("falls back to the favourites when the namespaces cannot be listed", () => {
    expect(nsChoices(null, ["", "default", "x"], "").map((c) => c.value)).toEqual(["", "default", "x"]);
    expect(nsChoices(null, ["", "default"], "other").map((c) => c.value)).toEqual(["other"]);
    expect(nsChoices(null, ["", "default"], "Bad Name!")).toEqual([]);
    expect(nsChoices(["a", "b"], [], "", false).map((c) => c.value)).toEqual(["a", "b"]);
  });

  it("handles non-ratio ready without desired, rows before cols, and deleting ok rows", () => {
    const judge = classifier("ready", [{ name: "READY", priority: 0 }]);
    expect(judge(["not-a-ratio"])).toBe("ok");
    const judgeNaN = classifier("ready", [{ name: "READY", priority: 0 }, { name: "DESIRED", priority: 0 }]);
    expect(judgeNaN(["bad", "3"])).toBe("ok");

    const t = new Tally("pod");
    t.apply({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "d", name: "p1", cells: ["p1", "Running"] }] });
    expect(t.ok).toBe(0);
    t.apply({ id: "1", t: "cols", cols: [{ name: "NAME", priority: 0 }, { name: "STATUS", priority: 0 }] });
    t.apply({ id: "1", t: "rows", rows: [{ uid: "u1", ns: "d", name: "p1", cells: ["p1", "Running"] }] });
    expect(t.ok).toBe(1);
    t.apply({ id: "1", t: "diff", del: ["u1"] });
    expect(t.ok).toBe(0);
  });
});

describe("a tally keeps what it has through a slow API server", () => {
  it("shows the data as stale with the reason, and reports other errors", () => {
    const t = new Tally("pod");
    t.apply({ id: "1", t: "cols", cols: cols("STATUS") });
    t.apply({ id: "1", t: "rows", rows: [row("1", "Running")] });
    t.apply({ id: "1", t: "stale", code: 503, message: "slow", reason: "apiserver_timeout" });
    expect(t.stale).toEqual({ code: 503, message: "slow", reason: "apiserver_timeout" });
    t.apply({ id: "1", t: "err", code: 504, message: "timeout", reason: "apiserver_timeout" });
    expect(t.stale).toEqual({ code: 504, message: "timeout", reason: "apiserver_timeout" });
    t.apply({ id: "1", t: "err", code: 500, message: "broken", reason: "internal" });
    expect(t.stale).toBeNull();
    expect(t.status).toBe("error");
  });
});

describe("a tally with nothing loaded yet", () => {
  it("shows no staleness, and keeps a stale reason only when given", () => {
    const t = new Tally("pod");
    t.apply({ id: "1", t: "stale", code: 503, message: "slow" });
    expect(t.stale).toBeNull();
    t.apply({ id: "1", t: "cols", cols: cols("STATUS") });
    t.apply({ id: "1", t: "rows", rows: [row("1", "Running")] });
    t.apply({ id: "1", t: "err", code: 503, message: "down" });
    expect(t.stale).toEqual({ code: 503, message: "down" });
  });
});
