import { describe, expect, it, vi } from "vitest";
import { fetchWholeLog, inWindow, probeLogTime } from "./export";

function setup(max?: number) {
  let on: (f: any) => void = () => {};
  const close = vi.fn();
  const ws = { openStream: (_m: any, h: any) => ((on = h.onFrame), { close } as any) };
  const sink = { progress: vi.fn(), done: vi.fn(), fail: vi.fn() };
  const job = fetchWholeLog(ws, {} as any, sink, max);
  return { send: (f: any) => on(f), sink, close, job };
}

describe("fetchWholeLog", () => {
  it("collects every line until the stream ends", () => {
    const t = setup();
    t.send({ t: "log", lines: ["a", "b"] });
    t.send({ t: "log", lines: ["c"] });
    t.send({ t: "end" });
    expect(t.sink.done).toHaveBeenCalledWith(["a\nb\n", "c\n"], 3, false);
  });

  it("cuts at the limit, closes the stream and ignores what follows", () => {
    const t = setup(4);
    t.send({ t: "log", lines: ["a", "b", "c"] });
    t.send({ t: "end" });
    expect(t.close).toHaveBeenCalled();
    expect(t.sink.done).toHaveBeenCalledTimes(1);
    expect(t.sink.done).toHaveBeenCalledWith(["a\nb\n"], 2, true);
  });

  it("reports a refusal, and a cancelled export saves nothing", () => {
    const t = setup();
    t.send({ t: "err", code: 403, message: "nope" });
    expect(t.sink.fail).toHaveBeenCalled();
    const c = setup();
    c.job.cancel();
    c.send({ t: "end" });
    expect(c.close).toHaveBeenCalled();
    expect(c.sink.done).not.toHaveBeenCalled();
  });
});

describe("time window", () => {
  const line = (s: number, text: string) => `2026-12-21T09:00:0${s}.5Z ${text}`;
  const from = Date.parse("2026-12-21T09:00:02Z");
  const to = Date.parse("2026-12-21T09:00:04Z");

  it("keeps the lines inside it, without the timestamps unless asked", () => {
    const lines = [line(1, "a"), line(2, "b"), line(3, "c"), line(4, "d")];
    expect(inWindow(lines, { from, to, keepTs: false })).toEqual({ lines: ["b", "c"], past: true });
    expect(inWindow(lines.slice(0, 2), { from, to, keepTs: true })).toEqual({ lines: [line(2, "b")], past: false });
  });

  it("stops the read at the first line after it", () => {
    let on: (f: any) => void = () => {};
    const close = vi.fn();
    const ws = { openStream: (_m: any, h: any) => ((on = h.onFrame), { close } as any) };
    const sink = { progress: vi.fn(), done: vi.fn(), fail: vi.fn() };
    fetchWholeLog(ws, {} as any, sink, undefined, { from, to, keepTs: false });
    on({ t: "log", lines: [line(3, "c"), line(5, "e")] });
    expect(close).toHaveBeenCalled();
    expect(sink.done).toHaveBeenCalledWith(["c\n"], 1, false);
  });

  it("probes the time of the first line and closes", () => {
    let on: (f: any) => void = () => {};
    const close = vi.fn();
    const ws = { openStream: (_m: any, h: any) => ((on = h.onFrame), { close } as any) };
    const done = vi.fn();
    probeLogTime(ws, {} as any, done, vi.fn());
    on({ t: "log", lines: [line(3, "c")] });
    on({ t: "end" });
    expect(close).toHaveBeenCalled();
    expect(done.mock.calls).toEqual([[Date.parse("2026-12-21T09:00:03.5Z")]]);
  });

  it("waits past empty batches, answers null for an empty log or a line without a time, and words a failure", () => {
    const probe = () => {
      let on: (f: any) => void = () => {};
      const close = vi.fn();
      const ws = { openStream: (_m: any, h: any) => ((on = h.onFrame), { close } as any) };
      const done = vi.fn();
      const fail = vi.fn();
      const job = probeLogTime(ws, {} as any, done, fail);
      return { send: (f: any) => on(f), done, fail, close, job };
    };
    const empty = probe();
    empty.send({ t: "log", lines: [] });
    expect(empty.done).not.toHaveBeenCalled();
    empty.send({ t: "end" });
    expect(empty.done.mock.calls).toEqual([[null]]);

    const untimed = probe();
    untimed.send({ t: "log", lines: ["no time here"] });
    expect(untimed.done.mock.calls).toEqual([[null]]);

    const lost = probe();
    lost.send({ t: "err", reason: "disconnected" });
    expect(lost.fail).toHaveBeenCalledWith("connection lost");
    const refused = probe();
    refused.send({ t: "err", code: 403, message: "nope" });
    expect(refused.fail).toHaveBeenCalledWith(expect.stringContaining("nope"));

    const cancelled = probe();
    cancelled.job.cancel();
    cancelled.send({ t: "end" });
    expect(cancelled.close).toHaveBeenCalled();
    expect(cancelled.done).not.toHaveBeenCalled();
  });

  it("says the connection was lost while the whole log is read, and reports progress until then", () => {
    const t = setup();
    t.send({ t: "log", lines: [] });
    t.send({ t: "other" });
    expect(t.sink.progress).toHaveBeenCalledWith(0);
    t.send({ t: "err", reason: "disconnected" });
    expect(t.sink.fail).toHaveBeenCalledWith("connection lost");
  });
});
