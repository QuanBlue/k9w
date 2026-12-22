import { describe, expect, it } from "vitest";
import { clearCompare, comparePick, pickForCompare } from "./compare";

describe("compare: the picked object", () => {
  it("keeps the last pick and clears it", () => {
    clearCompare();
    expect(comparePick()).toBeNull();
    pickForCompare({ path: "_/v1/pods/team-a/web-1", label: "Pod team-a/web-1", cluster: "default" });
    expect(comparePick()).toEqual({ path: "_/v1/pods/team-a/web-1", label: "Pod team-a/web-1", cluster: "default" });
    pickForCompare({ path: "_/v1/configmaps/team-a/cm", label: "ConfigMap team-a/cm", cluster: "default" });
    expect(comparePick()?.path).toBe("_/v1/configmaps/team-a/cm");
    clearCompare();
    expect(comparePick()).toBeNull();
  });
});
