import { describe, expect, it } from "vitest";
import { rowState, stateCols, statusClass } from "./status";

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
    ["Ready,SchedulingDisabled", "st-warn"],
  ])("%s -> %s", (s, c) => {
    expect(statusClass(s)).toBe(c);
  });

  it("handles non-ratio completions gracefully", () => {
    const jobs = stateCols([{ name: "COMPLETIONS", priority: 0 }]);
    expect(rowState(jobs, ["-"])).toBe("st-ok");
    expect(rowState(jobs, ["1/3"])).toBe("st-warn");
    expect(rowState(jobs, ["3/3"])).toBe("st-done");
  });
});
