import { describe, expect, it } from "vitest";
import { splitMessage } from "./Message";

const join = (t: string) => {
  const p = splitMessage(t);
  expect(p.subject + p.lines.join("")).toBe(t); // the text itself never changes
  return p;
};

describe("splitMessage", () => {
  it("takes the subject and one sentence a line", () => {
    expect(join("delete: the primary cluster is the one k9w runs with; only test and edit apply to it")).toEqual({
      subject: "delete: ",
      lines: ["the primary cluster is the one k9w runs with; ", "only test and edit apply to it"],
    });
    expect(join("It failed. Try again.").lines).toEqual(["It failed. ", "Try again."]);
  });

  it("keeps short dots, brackets and addresses whole", () => {
    expect(join("set e.g. v1.2 here").lines).toHaveLength(1);
    expect(join("refused (RBAC: list nodes; in metrics.k8s.io. Ask an admin)").lines).toHaveLength(1);
    expect(join("http://x:80 is down")).toEqual({ subject: "", lines: ["http://x:80 is down"] });
    expect(join("")).toEqual({ subject: "", lines: [""] });
  });

  it("keeps the lines of a message that has some", () => {
    expect(join("one\ntwo\n").lines).toEqual(["one\n", "two\n"]);
  });
});

describe("splitMessage at the end of the text", () => {
  it("does not split after a full stop with nothing following it", () => {
    expect(join("saved. ").lines).toEqual(["saved. "]);
  });
});
