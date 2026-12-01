import { describe, expect, it } from "vitest";
import { joinSelectors, MAX_SELECTOR, parseSelector } from "./selector";

describe("parseSelector", () => {
  it.each([
    ["app=web", "app=web"],
    ["app==web", "app=web"],
    [" app = web , tier != db ", "app=web,tier!=db"],
    ["app=web,tier!=db", "app=web,tier!=db"],
    ["env in (prod, staging)", "env in (prod,staging)"],
    ["env in(prod)", "env in (prod)"],
    ["env notin (dev,test),app", "env notin (dev,test),app"],
    ["legacy", "legacy"],
    ["!legacy", "!legacy"],
    ["! legacy", "!legacy"],
    ["app.kubernetes.io/name=web", "app.kubernetes.io/name=web"],
    ["empty=", "empty="],
    ["replicas>2,weight<10", "replicas>2,weight<10"],
    ["in=x", "in=x"],
  ])("%j -> %j", (input, ok) => {
    expect(parseSelector(input)).toEqual({ ok });
  });

  it.each([
    "",
    "app=web,",
    ",app",
    "=web",
    "!",
    "!=web",
    "app=we b",
    "app=-web",
    "-app",
    "app web",
    "env in prod",
    "env in (a",
    "env in a)",
    "env in ((a))",
    "env on (a)",
    "a/b/c=1",
    "Bad_Prefix/name=1",
    "n>x",
    `${"k".repeat(64)}=1`,
    `k=${"v".repeat(64)}`,
  ])("refuses %j", (input) => {
    const r = parseSelector(input);
    expect(r).toHaveProperty("error");
  });

  it("keeps to the server's length limit", () => {
    const long = Array.from({ length: 200 }, (_, i) => `key${i}=value`).join(",");
    expect(long.length).toBeGreaterThan(MAX_SELECTOR);
    expect(parseSelector(long)).toHaveProperty("error");
  });
});

describe("joinSelectors", () => {
  it("ands the parts that are there", () => {
    expect(joinSelectors("app=web", undefined, "tier=db")).toEqual({ ok: "app=web,tier=db" });
    expect(joinSelectors(undefined, "")).toEqual({ ok: "" });
  });
  it("refuses a result that is too long", () => {
    expect(joinSelectors("a=" + "x".repeat(MAX_SELECTOR), "b=1")).toHaveProperty("error");
  });
});
