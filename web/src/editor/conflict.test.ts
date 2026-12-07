import { describe, expect, it } from "vitest";
import { lineDiff, rebase, withoutNoise, withVersionOf } from "./conflict";

const doc = (rv: string, data: string, status = "", extra = "") =>
  `apiVersion: v1
kind: ConfigMap
metadata:
  generation: ${rv}
  managedFields:
  - apiVersion: v1
    manager: m${rv}
  name: a
  resourceVersion: "${rv}"
${extra}data:
  resourceVersion: "kept"
  k: ${data}
${status}`;
const status = (n: number) => `status:
  conditions:
  - n: ${n}
`;

describe("rebase", () => {
  it("moves the buffer onto a version where only bookkeeping changed", () => {
    const out = rebase(doc("1", "a"), doc("1", "mine"), doc("2", "a"));
    expect(out).toContain('  resourceVersion: "2"');
    expect(out).toContain("  k: mine");
    expect(out).toContain('  resourceVersion: "kept"');
  });
  it("takes their status when the user did not touch it", () => {
    const out = rebase(doc("1", "a", status(1)), doc("1", "mine", status(1)), doc("2", "a", status(2)));
    expect(out).toContain("- n: 2");
    expect(out).toContain("  k: mine");
  });
  it("refuses when somebody changed what is edited", () => {
    expect(rebase(doc("1", "a"), doc("1", "mine"), doc("2", "theirs"))).toBeNull();
    expect(rebase(doc("1", "a"), doc("1", "mine"), doc("2", "a", "", "  labels:\n    x: y\n"))).toBeNull();
  });
  it("refuses when both changed the status, or the buffer has no resourceVersion", () => {
    expect(rebase(doc("1", "a", status(1)), doc("1", "a", status(3)), doc("2", "a", status(2)))).toBeNull();
    expect(rebase(doc("1", "a"), doc("1", "mine").replace('  resourceVersion: "1"\n', ""), doc("2", "a"))).toBeNull();
    expect(withVersionOf("a: b\n", doc("2", "a"))).toBeNull();
  });
});

describe("lineDiff", () => {
  it("shows changed lines with context", () => {
    const a = "1\n2\n3\n4\n5\n6\n7\n8\n9\n";
    const b = "1\n2\n3\n4\nfive\n6\n7\n8\n9\n";
    expect(lineDiff(a, b, 1).map((l) => l.op + l.text)).toEqual(["…", " 4", "-5", "+five", " 6", "…"]);
  });
  it("handles additions and removals at the ends", () => {
    expect(lineDiff("a\nb", "b\nc", 0).map((l) => l.op + l.text)).toEqual(["-a", "…", "+c"]);
  });
  it("ignores noise once removed", () => {
    expect(lineDiff(withoutNoise(doc("1", "a")), withoutNoise(doc("2", "a"))).every((l) => l.op === "…")).toBe(true);
  });
  it("falls back to whole-block replacement when diff matrix exceeds MAX_CELLS", () => {
    const a = Array.from({ length: 2001 }, (_, i) => `a${i}`).join("\n");
    const b = Array.from({ length: 2001 }, (_, i) => `b${i}`).join("\n");
    const d = lineDiff(a, b, 0);
    expect(d.filter((l) => l.op === "-")).toHaveLength(2001);
    expect(d.filter((l) => l.op === "+")).toHaveLength(2001);
  });
});
