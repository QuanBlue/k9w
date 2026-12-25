import { describe, expect, it } from "vitest";
import { groupSteps, stepCount, type StepsBlock } from "./steps";
import type { Item } from "./wire";

const user: Item = { kind: "user", text: "q" };
const text = (t: string): Item => ({ kind: "text", text: t });
const tool = (name = "list", state: "start" | "ok" | "error" = "ok"): Item => ({ kind: "tool", tool: { call: name, name, target: "x", state } });
const sum: Item = { kind: "summary", text: "Worked" };
const shape = (items: Item[], running = false) =>
  groupSteps(items, running).map((b) => (b.kind === "steps" ? `steps${b.live ? "*" : ""}(${b.items.map((p) => p.index).join(",")})` : String(b.items[0]!.index)));

describe("groupSteps", () => {
  it("folds what was said and read before the answer into one block", () => {
    expect(shape([user, text("let me look"), tool(), tool(), text("one more"), tool(), text("answer"), sum])).toEqual(["0", "steps(1,2,3,4,5)", "6", "7"]);
  });
  it("leaves a turn without reads alone", () => {
    expect(shape([user, text("hi"), sum])).toEqual(["0", "1", "2"]);
    expect(shape([])).toEqual([]);
  });
  it("only the last turn is live, and only while it runs", () => {
    const items = [user, tool(), text("a"), sum, user, text("hm"), tool("logs", "start")];
    expect(shape(items, true)).toEqual(["0", "steps(1)", "2", "3", "4", "steps*(5,6)"]);
    expect(shape(items)).toEqual(["0", "steps(1)", "2", "3", "4", "steps(5,6)"]);
    // a new question that has no step yet does not open the turn before it
    expect(shape([user, tool(), text("a"), user], true)).toEqual(["0", "steps(1)", "2", "3"]);
  });
  it("keeps the words before a question or a proposal readable", () => {
    const q: Item = { kind: "question", question: { id: "1", text: "?", options: [] } };
    expect(shape([user, tool(), text("because"), tool("ask_user"), q])).toEqual(["0", "steps(1,3)", "2", "4"]);
    const p: Item = { kind: "proposal" };
    expect(shape([user, text("I would scale it"), tool("propose_action"), p, tool(), text("done")])).toEqual(["0", "1", "steps(2)", "3", "steps(4)", "5"]);
  });
  it("a system line in the middle does not split the steps", () => {
    expect(shape([user, tool(), { kind: "sys", text: "context compacted" }, tool(), text("a")])).toEqual(["0", "steps(1,3)", "2", "4"]);
  });
});

it("counts the steps and the failed ones", () => {
  const of = (...items: Item[]) => stepCount(groupSteps(items, false).find((b): b is StepsBlock => b.kind === "steps")!);
  expect(of(tool())).toBe("1 step");
  expect(of(text("a"), tool(), tool("logs", "error"))).toBe("2 steps · 1 failed");
});
