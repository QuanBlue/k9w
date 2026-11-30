import { describe, expect, it } from "vitest";
import { exportName, toMarkdown } from "./exportmd";
import type { Item } from "./wire";

const items: Item[] = [
  { kind: "user", text: "why does crashy crash?\nplease check" },
  { kind: "text", text: "Let me look.\n" },
  { kind: "tool", tool: { call: "c1", name: "describe", target: "describe pod ns/crashy", state: "ok", note: "58 lines" } },
  { kind: "tool", tool: { call: "c2", name: "logs", target: "logs crashy/main", state: "error", note: "forbidden" } },
  { kind: "question", question: { id: "q", text: "Changed recently?", options: ["Yes", "No"] } },
  { kind: "answer", text: "No" },
  { kind: "text", text: "It exits with 1.\n\n```\nexit 1\n```" },
  {
    kind: "proposal",
    outcome: "rejected",
    proposal: { id: "p", kind: "scale", gvr: "apps/v1/deployments", namespace: "ns", name: "web", reason: "r", risk: "r", undo: "u", executable: true, typeName: false, expires: "2030-01-01T00:00:00Z" },
  },
];

describe("export", () => {
  it("names the file by date", () => {
    expect(exportName(new Date(2026, 10, 3))).toBe("k9w-assistant-2026-11-03.md");
  });

  it("writes messages, answers, read summaries, questions and proposals", () => {
    const md = toMarkdown(items, { model: "Fake Small", goal: "keep it up", ns: "ns", date: new Date(2026, 10, 30, 12) });
    expect(md).toContain("# k9w assistant conversation");
    expect(md).toContain("Model: Fake Small");
    expect(md).toContain("Namespace: ns");
    expect(md).toContain("**Goal:** keep it up");
    expect(md).toContain("## You\n\n> why does crashy crash?\n> please check");
    expect(md).toContain("- read: describe pod ns/crashy (ok, 58 lines)\n- read: logs crashy/main (failed, forbidden)\n\n**Question:** Changed recently?\n1. Yes\n2. No");
    expect(md).toContain("**Your answer:** No");
    expect(md).toContain("```\nexit 1\n```");
    expect(md).toMatch(/\*\*Proposal:\*\* .*web.*\(rejected\)/);
    expect(md.endsWith("\n")).toBe(true);
    expect(md).not.toMatch(/\n{3,}/);
  });

  it("an empty conversation still has a heading, and invisible characters are marked", () => {
    expect(toMarkdown([], { date: new Date(2026, 0, 1) })).toContain("# k9w assistant conversation");
    expect(toMarkdown([{ kind: "user", text: "a‮b" }], { date: new Date() })).toContain("‹U+202E›");
  });
});
