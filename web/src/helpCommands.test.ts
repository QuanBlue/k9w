import { describe, expect, it } from "vitest";
import { BUILTINS, PORT_FORWARD_WORDS } from "./command";
import { commandRows } from "./helpCommands";

describe("commandRows", () => {
  it("names every command word", () => {
    const text = commandRows({ ai: true, portForward: true, admin: true }).flat().join(" ");
    for (const w of [...BUILTINS, ...PORT_FORWARD_WORDS, "ai", "aikeys", "ns", "helm"]) {
      expect(text, w).toMatch(new RegExp(`:${w}(?![\\w-])`));
    }
  });
  it("leaves out what is off", () => {
    const text = commandRows({}).flat().join(" ");
    expect(text).not.toMatch(/:pf|:ai\b|:users|:backup/);
    expect(text).toContain(":guide");
  });
  it("lists :rightsizing and :rsz only when right-sizing is on", () => {
    expect(commandRows({ rightSizing: true }).flat().join(" ")).toMatch(/:rightsizing .*\(also :rsz\)/);
    expect(commandRows({}).flat().join(" ")).not.toContain(":rightsizing");
  });
  it("lists :traffic and :tm only when traffic map is on", () => {
    expect(commandRows({ trafficMap: true }).flat().join(" ")).toMatch(/:traffic .*\(also :tm\)/);
    expect(commandRows({}).flat().join(" ")).not.toContain(":traffic");
  });
  it("lists :security only when security check is on and allowed", () => {
    expect(commandRows({ security: true }).flat().join(" ")).toContain(":security");
    expect(commandRows({}).flat().join(" ")).not.toContain(":security");
  });
});
