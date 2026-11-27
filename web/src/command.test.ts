import { describe, expect, it } from "vitest";
import { parseCommand } from "./command";

describe("parseCommand", () => {
  it.each([
    ["pods", { kind: "resource", resource: "pods" }],
    [":pods", { kind: "resource", resource: "pods" }],
    ["  po  ", { kind: "resource", resource: "pods" }],
    ["Pod", { kind: "resource", resource: "pods" }],
    ["ns", { kind: "ns" }],
    ["namespaces", { kind: "ns" }],
    ["ns kube-system", { kind: "ns", name: "kube-system" }],
    [":ns   team-a ", { kind: "ns", name: "team-a" }],
    ["help", { kind: "help" }],
  ])("%j", (input, want) => {
    expect(parseCommand(input)).toEqual(want);
  });

  it("returns null for empty input", () => {
    expect(parseCommand("")).toBeNull();
    expect(parseCommand(" : ")).toBeNull();
  });

  it.each([
    ["ns Bad_Name", "invalid namespace"],
    ["ns a b", "usage"],
    ["ns " + "a".repeat(64), "invalid namespace"],
    ["pods extra", "takes no arguments"],
    ["deploy", "unknown command"],
  ])("%j is an error", (input, msg) => {
    const c = parseCommand(input);
    expect(c?.kind).toBe("error");
    expect(c && c.kind === "error" ? c.message : "").toContain(msg);
  });
});
