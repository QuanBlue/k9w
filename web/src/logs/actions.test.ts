import { describe, expect, it } from "vitest";
import { headRoom, linesText, markLine, PRESETS, rangeOf, ruleLabel, saveName } from "./actions";
import { LogBuffer } from "./buffer";

describe("log range presets", () => {
  it("are tail, head, 1m, 5m, 15m, 30m, 1h on keys 0-6", () => {
    expect(PRESETS.map((p) => p.label)).toEqual(["tail", "head", "1m", "5m", "15m", "30m", "1h"]);
  });
  it("map to the request range", () => {
    expect(rangeOf(PRESETS[0]!)).toEqual({ tailLines: 200 });
    expect(rangeOf(PRESETS[1]!)).toEqual({}); // head: the whole log from the start
    expect(rangeOf(PRESETS[2]!)).toEqual({ sinceSeconds: 60 });
    expect(rangeOf(PRESETS[6]!)).toEqual({ sinceSeconds: 3600 });
  });
  it("head takes lines until the buffer is full", () => {
    expect(headRoom(0, 5000, 10)).toBe(10);
    expect(headRoom(4995, 5000, 10)).toBe(5);
    expect(headRoom(5000, 5000, 10)).toBe(0);
  });
});

describe("mark, copy and save", () => {
  const d = new Date(2026, 10, 28, 9, 5, 7);
  it("marks with the time", () => {
    expect(markLine(d)).toBe("── mark 09:05:07 ──");
    expect(ruleLabel(markLine(d))).toBe("mark 09:05:07");
  });
  it("copies the filtered lines, with timestamps only when shown", () => {
    const b = new LogBuffer(10);
    b.push(["2026-11-28T09:00:00Z alpha", "2026-11-28T09:00:01Z beta", "gamma"]);
    expect(linesText(b, false)).toBe("alpha\nbeta\ngamma\n");
    expect(linesText(b, true)).toBe("2026-11-28T09:00:00Z alpha\n2026-11-28T09:00:01Z beta\ngamma\n");
    b.setFilter("beta");
    expect(linesText(b, false)).toBe("beta\n");
    b.setFilter("nothing");
    expect(linesText(b, false)).toBe("");
  });
  it("names the saved file after the pod, container and time", () => {
    expect(saveName("web-1", "app", d)).toBe("web-1-app-20261128-090507.log");
    expect(saveName("web-1", "", d)).toBe("web-1-20261128-090507.log");
    expect(saveName("a/b", "c d", d)).toBe("a_b-c_d-20261128-090507.log");
  });
});

describe("rule lines", () => {
  it("takes the label of a separator and leaves other lines alone", () => {
    expect(ruleLabel("── stream ended ──")).toBe("stream ended");
    expect(ruleLabel("── reconnected: lines written while offline may be repeated or missing ──")).toBe("reconnected: lines written while offline may be repeated or missing");
    expect(ruleLabel("──── mark 1 ────────")).toBe("mark 1");
    expect(ruleLabel("a normal line")).toBeUndefined();
    expect(ruleLabel("── not closed")).toBeUndefined();
  });
});
