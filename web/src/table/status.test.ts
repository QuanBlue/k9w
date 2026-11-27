import { describe, expect, it } from "vitest";
import { statusClass } from "./status";

describe("statusClass", () => {
  it.each([
    ["Running", "st-ok"],
    ["Pending", "st-warn"],
    ["ContainerCreating", "st-warn"],
    ["Init:0/1", "st-warn"],
    ["CrashLoopBackOff", "st-err"],
    ["ImagePullBackOff", "st-err"],
    ["ErrImagePull", "st-err"],
    ["Error", "st-err"],
    ["OOMKilled", "st-err"],
    ["Init:CrashLoopBackOff", "st-err"],
    ["Evicted", "st-err"],
    ["Completed", "st-done"],
    ["Terminating", "st-term"],
  ])("%s -> %s", (s, c) => {
    expect(statusClass(s)).toBe(c);
  });
});
