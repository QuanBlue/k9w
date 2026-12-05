import { describe, expect, it } from "vitest";
import { formatMs, formatSecs, toolFacts } from "./tool";

describe("tool line details", () => {
  it("formats the time", () => {
    expect(formatMs(0)).toBe("under 1 ms");
    expect(formatMs(42.4)).toBe("42 ms");
    expect(formatMs(1500)).toBe("1.5 s");
    expect(formatMs(12_400)).toBe("12 s");
    expect(formatMs(125_000)).toBe("2m 05s");
  });

  it("counts a running read or turn", () => {
    expect(formatSecs(430)).toBe("0.4s");
    expect(formatSecs(12_340)).toBe("12.3s");
    expect(formatSecs(65_000)).toBe("1m 05s");
    expect(formatSecs(-5)).toBe("0.0s");
  });

  it("an ok read says it ran, with the result and the time", () => {
    const f = toolFacts({ call: "c1", name: "list", target: "pods in default", state: "ok", note: "10 rows", ms: 230 });
    expect(f).toEqual([
      { k: "status", v: "ran, ok" },
      { k: "tool", v: "list" },
      { k: "target", v: "pods in default" },
      { k: "result", v: "10 rows" },
      { k: "took", v: "230 ms" },
    ]);
  });

  it("a failed read shows the error note; a running one has no result yet", () => {
    const e = toolFacts({ call: "c1", name: "logs", target: "logs a/b", state: "error", note: "forbidden" });
    expect(e.find((x) => x.k === "status")?.v).toBe("failed");
    expect(e.find((x) => x.k === "error")?.v).toBe("forbidden");
    expect(e.find((x) => x.k === "took")?.v).toBe("-");
    const r = toolFacts({ call: "c1", name: "logs", target: "logs a/b", state: "start" });
    expect(r.map((x) => x.k)).toEqual(["status", "tool", "target"]);
  });
});

describe("toolFacts edge cases", () => {
  it("handles empty target, error with no note, and missing duration", () => {
    expect(toolFacts({ call: "1", name: "list_pods", target: "", state: "error" })).toEqual([
      { k: "status", v: "failed" },
      { k: "tool", v: "list_pods" },
      { k: "target", v: "-" },
      { k: "error", v: "no detail" },
      { k: "took", v: "-" },
    ]);
    expect(toolFacts({ call: "2", name: "list_pods", target: "pods", state: "ok", note: "", ms: 5 })).toEqual([
      { k: "status", v: "ran, ok" },
      { k: "tool", v: "list_pods" },
      { k: "target", v: "pods" },
      { k: "result", v: "ok" },
      { k: "took", v: "5 ms" },
    ]);
  });
});
