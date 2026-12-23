import { describe, expect, it } from "vitest";
import { approxTokens, clock, formatElapsed, phaseOf, spinnerFrame, SPINNER, statusDetail, STALL_MS, summaryHover, summaryLine, textHover, toolBrief, toolHover, verbFor, VERBS } from "./turn";
import type { Item, ToolEvent } from "./wire";

const tool = (state: ToolEvent["state"], extra: Partial<ToolEvent> = {}): ToolEvent => ({ call: "c", name: "get_logs", target: "web-0/app", state, ...extra });
const turn = (t0: number, last = t0, chars = 0) => ({ t0, last, chars });

describe("spinner and verb", () => {
  it("cycles the frames and holds still on request", () => {
    expect(spinnerFrame(0)).toBe(SPINNER[0]);
    expect(spinnerFrame(SPINNER.length + 2)).toBe(SPINNER[2]);
    expect(spinnerFrame(-1)).toBe(SPINNER[SPINNER.length - 1]);
    expect(spinnerFrame(3, true)).toBe("✻");
  });
  it("picks a verb per turn, the same one each time", () => {
    expect(VERBS).toContain(verbFor(1_700_000_000_123));
    expect(verbFor(5)).toBe(verbFor(5));
  });
});

describe("formatting", () => {
  it("counts whole seconds", () => {
    expect(formatElapsed(0)).toBe("0s");
    expect(formatElapsed(12_900)).toBe("12s");
    expect(formatElapsed(125_000)).toBe("2m 05s");
    expect(formatElapsed(-5)).toBe("0s");
  });
  it("shows the local time as HH:MM", () => {
    expect(clock(new Date(2026, 10, 30, 9, 5, 7).getTime())).toBe("09:05");
  });
  it("estimates tokens from characters", () => {
    expect(approxTokens(0)).toBe(0);
    expect(approxTokens(2)).toBe(1);
    expect(approxTokens(400)).toBe(100);
  });
});

describe("the phase of a running turn", () => {
  const user: Item = { kind: "user", text: "q" };
  it("is thinking until something arrives", () => {
    expect(phaseOf([user], "", turn(0), 3000)).toEqual({ label: "thinking", stalled: false });
  });
  it("names the tool in flight, and writing while text streams in", () => {
    expect(phaseOf([user, { kind: "tool", tool: tool("start") }], "", turn(0, 1000), 2000).label).toBe("running get_logs");
    expect(phaseOf([user, { kind: "text", text: "a" }], "", turn(0, 1000), 1500).label).toBe("writing");
    // the text stopped coming: the model is thinking again
    expect(phaseOf([user, { kind: "text", text: "a" }], "", turn(0, 1000), 6000).label).toBe("thinking");
    expect(phaseOf([user, { kind: "tool", tool: tool("ok") }], "", turn(0, 1000), 1500).label).toBe("thinking");
  });
  it("waits for you when a question or proposal is pending", () => {
    expect(phaseOf([user], "question", turn(0), 99_000)).toEqual({ label: "waiting for you", stalled: false });
  });
  it("warns when nothing arrived for a long time", () => {
    const p = phaseOf([user], "", turn(0, 1000), 1000 + STALL_MS + 4000);
    expect(p.stalled).toBe(true);
    expect(p.label).toBe("thinking · no response for 24s");
    expect(phaseOf([user], "", turn(0, 1000), 1000 + STALL_MS).stalled).toBe(false);
  });
});

describe("status line", () => {
  it("joins elapsed time, tokens when there are some, and the phase", () => {
    const items: Item[] = [{ kind: "user", text: "q" }];
    expect(statusDetail(turn(0), items, "", 3000)).toEqual({ text: "3s · thinking", stalled: false });
    expect(statusDetail(turn(0, 2500, 304), [...items, { kind: "text", text: "x" }], "", 3000).text).toBe("3s · ↓ ~76 tokens · writing");
  });
});

describe("summary line", () => {
  const at = new Date(2026, 10, 30, 19, 9, 3).getTime();
  it("says how the turn ended", () => {
    expect(summaryLine("answer", 12_000, at)).toEqual({ text: "Worked for 12s · done 19:09", tone: "ok" });
    expect(summaryLine("question", 2000, at).tone).toBe("ok");
    expect(summaryLine("stopped", 4000, at)).toEqual({ text: "Stopped after 4s", tone: "stop" });
    expect(summaryLine("error", 3000, at)).toEqual({ text: "Failed after 3s", tone: "fail" });
    expect(summaryLine("limit", 3000, at).tone).toBe("fail");
    expect(summaryLine("failed", 3000, at).tone).toBe("fail");
  });
  it("has a hover with the total, tokens and the time", () => {
    const it: Item = { kind: "summary", tone: "ok", at: at - 12_000, end: at, usage: { in: 300, out: 40 } };
    expect(summaryHover(it)).toBe("done · 12s total · 300 in / 40 out tokens · 19:09:03");
    expect(summaryHover({ kind: "summary", tone: "stop" })).toBe("stopped");
    expect(summaryHover({ kind: "summary", tone: "fail" })).toBe("failed");
  });
});

describe("hovers", () => {
  const t0 = new Date(2026, 10, 30, 19, 9, 0).getTime();
  it("tells a finished tool's status and duration", () => {
    expect(toolHover({ kind: "tool", tool: tool("ok", { ms: 1234 }), at: t0, end: t0 + 1234 }, 0)).toBe("done · 1.2s · 19:09:01");
    expect(toolHover({ kind: "tool", tool: tool("error", { ms: 80 }), at: t0, end: t0 + 80 }, 0)).toBe("failed · 80 ms · 19:09:00");
    expect(toolHover({ kind: "tool", tool: tool("ok") }, 0)).toBe("done");
  });
  it("counts the running one so far", () => {
    expect(toolHover({ kind: "tool", tool: tool("start"), at: t0 }, t0 + 3200)).toBe("running · 3s so far");
  });
  it("tells an answer's length", () => {
    const it: Item = { kind: "text", text: "x".repeat(1360), at: t0, end: t0 + 12_000 };
    expect(textHover(it, false, 0)).toBe("answer · 12s total · ~340 tokens");
    expect(textHover(it, true, t0 + 5000)).toBe("writing · 5s so far");
  });
});

describe("the detail line under a tool", () => {
  it("names the tool, its target and the result", () => {
    expect(toolBrief(tool("ok", { note: "200 lines" }))).toBe("get_logs web-0/app → 200 lines");
    expect(toolBrief(tool("error", { note: "forbidden" }))).toBe("get_logs web-0/app → forbidden");
    expect(toolBrief(tool("start"))).toBe("get_logs web-0/app …");
    expect(toolBrief(tool("ok"))).toBe("get_logs web-0/app → ok");
    expect(toolBrief(tool("ok", { name: "events", target: "events in default", note: "1 event" }))).toBe("events in default → 1 event");
    expect(toolBrief(tool("ok", { name: "list", target: "listeners in default" }))).toBe("list listeners in default → ok");
  });
});

describe("formatMsShort >= 10s", () => {
  it("delegates 10s and above to formatElapsed and covers hover/phase/brief edge cases", async () => {
    const { formatMsShort, phaseOf, toolHover, textHover, summaryHover, toolBrief } = await import("./turn");
    expect(formatMsShort(0)).toBe("under 1 ms");
    expect(formatMsShort(12_000)).toBe("12s");
    expect(formatMsShort(65_000)).toBe("1m 05s");

    expect(phaseOf([], "", null, 1000)).toEqual({ label: "thinking", stalled: false });
    expect(toolHover({ kind: "tool" }, 1000)).toBe("");
    expect(toolHover({ kind: "tool", tool: tool("start") }, 1000)).toBe("running");
    expect(toolHover({ kind: "tool", tool: tool("ok"), at: 1000, end: 1500 }, 2000)).toContain("500 ms");
    expect(toolHover({ kind: "tool", tool: tool("ok") }, 2000)).toBe("done");
    expect(textHover({ kind: "text" }, false, 1000)).toBe("answer");
    expect(summaryHover({ kind: "summary", tone: "stop" })).toBe("stopped");
    expect(summaryHover({ kind: "summary", tone: "fail" })).toBe("failed");
    expect(toolBrief({ call: "1", name: "", target: "", state: "start" })).toBe("…");
    expect(toolBrief({ call: "1", name: "", target: "", state: "error" })).toBe("failed");
    expect(toolBrief({ call: "1", name: "get", target: "pod/a", state: "error" })).toBe("get pod/a → failed");
  });
});
