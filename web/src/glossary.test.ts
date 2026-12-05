import { describe, expect, it } from "vitest";
import { columnMatches, glossaryText, pageOfColumn, termMatches, type GColumn, type GPage } from "./glossary";

describe("glossary filters", () => {
  const col: GColumn = { name: "STATUS", line: "where the pod is", values: [{ label: "Phase", values: [{ v: "Running", tone: "ok", means: "all good" }, { v: "Failed", tone: "err", means: "it stopped", todo: "read the logs" }] }, { values: [{ v: "Pending", tone: "warn", means: "waiting" }] }] };

  it("an empty filter matches every column", () => {
    expect(columnMatches(col, "  ")).toBe(true);
    expect(columnMatches({ name: "AGE", line: "how old" }, "")).toBe(true);
  });

  it("a column matches its name, line, group label, values, meanings and what to do", () => {
    for (const q of ["status", "POD IS", "phase", "running", "stopped", "LOGS", "waiting"]) expect(columnMatches(col, q)).toBe(true);
    expect(columnMatches(col, "nothing")).toBe(false);
    expect(columnMatches({ name: "AGE", line: "how old" }, "old")).toBe(true);
  });

  it("glossaryText joins name, line, labels and values, skipping empty parts", () => {
    expect(glossaryText(col)).toBe("STATUS where the pod is Phase Running all good Failed it stopped read the logs Pending waiting");
    expect(glossaryText({ name: "AGE", line: "" })).toBe("AGE");
  });

  it("pageOfColumn finds the page whose column list names it, or -1", () => {
    const pages = [{ title: "Intro" }, { title: "Use", columns: [{ name: "CPU, MEM", line: "" }] }] as unknown as GPage[];
    expect(pageOfColumn(pages, " mem ")).toBe(1);
    expect(pageOfColumn(pages, "AGE")).toBe(-1);
    expect(pageOfColumn(pages, " ")).toBe(-1);
  });

  it("a term matches its name or its definition, any case", () => {
    expect(termMatches(["Pod", "the smallest unit"], "")).toBe(true);
    expect(termMatches(["Pod", "the smallest unit"], " pod ")).toBe(true);
    expect(termMatches(["Pod", "the smallest unit"], "SMALLEST")).toBe(true);
    expect(termMatches(["Pod", "the smallest unit"], "node")).toBe(false);
  });
});
