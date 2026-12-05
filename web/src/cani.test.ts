import { describe, expect, it } from "vitest";
import { checkTarget, parseCanI } from "./cani";

describe("parseCanI", () => {
  it("lists the rules of a namespace", () => {
    expect(parseCanI([])).toEqual({});
    expect(parseCanI(["team"])).toEqual({ ns: "team" });
    expect(parseCanI(["-n", "team", "--as", "bob"])).toEqual({ ns: "team", as: "bob" });
    expect(parseCanI(["--as=bob@example.com"])).toEqual({ as: "bob@example.com" });
  });
  it("asks one question", () => {
    expect(parseCanI(["delete", "pods"])).toEqual({ check: { verb: "delete", resource: "pods" } });
    expect(parseCanI(["GET", "Secrets", "db", "-n", "all"])).toEqual({ ns: "", check: { verb: "get", resource: "secrets", name: "db" } });
  });
  it("refuses what it cannot mean", () => {
    for (const bad of [["delete"], ["a", "b"], ["all"], ["--as"], ["--as", "a/b"], ["--as", ".."], ["-n"], ["-n", "Bad_NS"], ["Bad_NS"], ["get", "pods", "x", "y"], ["team", "-n", "other"]]) {
      expect(parseCanI(bad), bad.join(" ")).toHaveProperty("error");
    }
  });
});

describe("checkTarget", () => {
  const known = (n: string) => (n === "deploy" ? { group: "apps", resource: "deployments" } : undefined);
  it("expands an alias and keeps the subresource", () => {
    expect(checkTarget("deploy/scale", known)).toEqual({ group: "apps", resource: "deployments/scale" });
    expect(checkTarget("widgets.example.com", known)).toEqual({ group: "example.com", resource: "widgets" });
    expect(checkTarget("pods/exec", known)).toEqual({ group: "", resource: "pods/exec" });
  });
});
