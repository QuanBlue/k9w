import { describe, expect, it } from "vitest";
import { linesText } from "./actions";
import { LogBuffer, splitTimestamp } from "./buffer";

const texts = (b: LogBuffer) => Array.from({ length: b.length }, (_, i) => b.at(i)!.text);

describe("LogBuffer", () => {
  it("keeps at most cap lines, dropping the oldest", () => {
    const b = new LogBuffer(5);
    b.push(["1", "2", "3"]);
    b.push(["4", "5", "6", "7"]);
    expect(texts(b)).toEqual(["3", "4", "5", "6", "7"]);
    expect(b.held).toBe(5);
    expect(b.dropped).toBe(2);
    expect(b.at(5)).toBeUndefined();
    expect(b.at(-1)).toBeUndefined();
  });

  it("stays bounded under a long stream", () => {
    const b = new LogBuffer(1000);
    for (let i = 0; i < 200; i++) b.push(Array.from({ length: 500 }, (_, k) => `line ${i * 500 + k}`));
    expect(b.held).toBe(1000);
    expect(b.at(0)!.text).toBe("line 99000");
    expect(b.at(999)!.text).toBe("line 99999");
  });

  it("truncates huge lines", () => {
    const b = new LogBuffer(5, 10);
    b.push(["x".repeat(25)]);
    expect(b.at(0)!.text).toBe("x".repeat(10) + "… [15 more chars]");
  });

  it("splits RFC 3339 timestamps", () => {
    expect(splitTimestamp("2026-11-27T10:00:00.123456789Z hello")).toEqual({ ts: "2026-11-27T10:00:00.123456789Z", text: "hello" });
    expect(splitTimestamp("2026-11-27T10:00:00+01:00 x")).toEqual({ ts: "2026-11-27T10:00:00+01:00", text: "x" });
    expect(splitTimestamp("no ts here")).toEqual({ ts: "", text: "no ts here" });
    const b = new LogBuffer(5);
    b.push(["2026-11-27T10:00:00Z GET /"]);
    expect(b.at(0)).toMatchObject({ ts: "2026-11-27T10:00:00Z", text: "GET /" });
  });

  it("filters incrementally, with ! inversion, and keeps marker lines", () => {
    const b = new LogBuffer(100);
    b.push(["INFO a", "ERROR b", "INFO c"]);
    expect(b.filterText).toBe("");
    b.setFilter("error");
    expect(b.filterText).toBe("error");
    expect(texts(b)).toEqual(["ERROR b"]);
    b.push(["error d", "INFO e"]);
    expect(texts(b)).toEqual(["ERROR b", "error d"]);
    b.mark("── stream ended ──");
    expect(texts(b)).toEqual(["ERROR b", "error d", "── stream ended ──"]);
    b.setFilter("!info");
    expect(b.filterText).toBe("!info");
    expect(texts(b)).toEqual(["ERROR b", "error d", "── stream ended ──"]);
    b.setFilter("");
    expect(b.filterText).toBe("");
    expect(b.length).toBe(6);
  });

  it("drops filtered entries together with their lines", () => {
    const b = new LogBuffer(4);
    b.setFilter("hit");
    b.push(["hit 1", "miss", "hit 2", "miss"]);
    expect(texts(b)).toEqual(["hit 1", "hit 2"]);
    b.push(["hit 3", "miss"]);
    expect(texts(b)).toEqual(["hit 2", "hit 3"]);
    for (let i = 0; i < 10_000; i++) b.push([i % 2 ? "miss" : `hit ${i}`]);
    expect(b.length).toBe(2);
    expect(texts(b)).toEqual(["hit 9996", "hit 9998"]);
  });

  it("finds lines by seq through the filter", () => {
    const b = new LogBuffer(10);
    b.push(["a", "hit", "b", "hit2"]);
    const seq = b.at(3)!.seq;
    expect(b.indexOfSeq(seq)).toBe(3);
    expect(b.indexOfSeq(-1)).toBe(-1);
    expect(b.indexOfSeq(999)).toBe(-1);
    b.setFilter("hit");
    expect(b.indexOfSeq(seq)).toBe(1);
    expect(b.indexOfSeq(b.at(0)!.seq)).toBe(0);
    expect(b.indexOfSeq(999)).toBe(-1);
  });

  it("clear empties the buffer and keeps seqs unique", () => {
    const b = new LogBuffer(10);
    b.push(["a"]);
    const s = b.at(0)!.seq;
    b.clear();
    expect(b.length).toBe(0);
    b.push(["b"]);
    expect(b.at(0)!.seq).toBeGreaterThan(s);
  });

  it("holds incoming lines when full instead of evicting visible lines, then flushes FIFO on resume", () => {
    const b = new LogBuffer(3);
    b.push(["a", "b", "c"]);
    const seqB = b.at(1)!.seq;
    const revBefore = b.revision;

    b.setHold(true);
    b.push(["d", "e"]);
    expect(texts(b)).toEqual(["a", "b", "c"]);
    expect(b.indexOfSeq(seqB)).toBe(1);
    expect(b.pendingTotal).toBe(2);
    expect(b.revision).toBe(revBefore);

    // Pushing past pending cap drops oldest pending lines while keeping visible buffer intact
    b.push(["f", "g"]);
    expect(texts(b)).toEqual(["a", "b", "c"]);
    expect(b.pendingTotal).toBe(4);
    expect(b.dropped).toBe(1);

    // Resuming flushes retained pending lines in order with contiguous seqs
    const flushed = b.setHold(false);
    expect(flushed).toBe(4);
    expect(b.pendingTotal).toBe(0);
    expect(texts(b)).toEqual(["e", "f", "g"]);
    expect(b.at(0)!.seq).toBe(seqB + 2);
    expect(b.at(2)!.seq).toBe(b.at(0)!.seq + 2);
    expect(b.revision).toBeGreaterThan(revBefore);

    // clear() while held discards pending lines too
    b.setHold(true);
    b.push(["x", "y"]);
    expect(b.pendingTotal).toBe(2);
    b.clear();
    expect(b.pendingTotal).toBe(0);
    expect(b.setHold(false)).toBe(0);
  });
});

describe("tagged lines (logs of several pods)", () => {
  const tag = { text: "web-a/app", colour: 0 };
  it("filters on the tag only while the prefix is shown", () => {
    const b = new LogBuffer(10);
    b.push(["2026-01-01T00:00:00Z one"], tag);
    b.push(["two"], { text: "web-b/app", colour: 1 });
    b.setFilter("web-a");
    expect(texts(b)).toEqual(["one"]);
    b.setMatchTags(false);
    expect(texts(b)).toEqual([]);
    b.setMatchTags(true);
    b.setFilter("!web-a");
    expect(texts(b)).toEqual(["two"]);
  });
  it("copies the prefix and the timestamp only when shown", () => {
    const b = new LogBuffer(10);
    b.push(["2026-01-01T00:00:00Z one"], tag);
    b.mark("── m ──");
    expect(linesText(b, true, true)).toBe("web-a/app 2026-01-01T00:00:00Z one\n── m ──\n");
    expect(linesText(b, false, false)).toBe("one\n── m ──\n");
    expect(linesText(b, false)).toBe("one\n── m ──\n");
  });
});
