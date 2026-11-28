import { describe, expect, it } from "vitest";
import type { Features } from "./api";
import { formatUpdated, helmHidden, historyRows, isHelmRes, latestRevision, valuesKey, valuesTitle } from "./helm";
import { BINDINGS, bindingsFor } from "./keys";
import { formatRoute, parseRoute } from "./router";
import { statusClass } from "./table/status";
import { armReveal, disabledReason, takeReveal, writeCtxs } from "./writes";

const base: Features = { readOnly: true, exec: false, secretReveal: false, portForward: false };
const helm = { group: "helm.w9s.io", resource: "helm" };
const revs = [
  { revision: 1, updated: "2026-11-01T10:00:00Z", status: "superseded", chart: "web-1.0.0", appVersion: "2.0", description: "Install complete" },
  { revision: 2, updated: "", status: "deployed", chart: "web-1.0.0", appVersion: "2.0", description: "Upgrade complete" },
];

describe("helm rows", () => {
  it("builds a row per revision, named by the revision", () => {
    const rows = historyRows("default", revs);
    expect(rows.map((r) => [r.uid, r.ns, r.name])).toEqual([
      ["1", "default", "1"],
      ["2", "default", "2"],
    ]);
    expect(rows[1]!.cells).toEqual([2, "<unknown>", "deployed", "web-1.0.0", "2.0", "Upgrade complete"]);
  });
  it("formats the update time in local time, or marks it unknown", () => {
    expect(formatUpdated("2026-11-01T10:00:00Z")).toMatch(/^2026-11-0\d \d\d:\d\d:\d\d$/);
    expect(formatUpdated("garbage")).toBe("<unknown>");
  });
  it("finds the latest revision", () => {
    expect(latestRevision(revs)).toBe(2);
    expect(latestRevision([])).toBe(0);
  });
  it("keys and titles", () => {
    expect(valuesKey("a", "b")).toBe("helm-values:a/b");
    expect(valuesTitle(true)).toBe("Values (all)");
    expect(valuesTitle(false)).toBe("Values");
    expect(isHelmRes(helm)).toBe(true);
    expect(isHelmRes({ group: "" })).toBe(false);
  });
});

describe("helm gating", () => {
  it("hides what the server refuses", () => {
    expect(helmHidden(base)).toEqual(["values", "delete", "rollback"]);
    expect(helmHidden({ ...base, readOnly: false })).toEqual(["values"]);
    expect(helmHidden({ ...base, readOnly: false, secretReveal: true })).toEqual([]);
  });
  it("explains why an action is off", () => {
    expect(disabledReason("values", helm, base)).toMatch(/Helm values/);
    expect(disabledReason("values", helm, { ...base, secretReveal: true })).toBeNull();
    expect(disabledReason("rollback", helm, base)).toMatch(/rolling back/);
    expect(disabledReason("delete", helm, base)).toMatch(/uninstalling/);
    expect(disabledReason("delete", helm, { ...base, readOnly: false })).toBeNull();
  });
  it("offers only uninstall as a write context", () => {
    expect(writeCtxs(helm)).toEqual(["delete"]);
  });
  it("the values key press arms the reveal once", () => {
    const k = valuesKey("default", "web");
    expect(takeReveal(k)).toBe(false);
    armReveal(k);
    expect(takeReveal(k)).toBe(true);
    expect(takeReveal(k)).toBe(false);
  });
});

describe("helm keys", () => {
  const keysOf = (ctx: Parameters<typeof bindingsFor>[0]) => bindingsFor(ctx).map((b) => `${b.keys[0]}:${b.action}`);
  it("binds v and r on the list, r in the history, v in the values view", () => {
    expect(keysOf(["helm"])).toEqual(expect.arrayContaining(["v:values", "r:history"]));
    expect(keysOf(["helmhist"])).toContain("r:rollback");
    expect(keysOf(["hvalues"])).toContain("v:values");
  });
  it("has no clashing keys inside one context", () => {
    for (const ctx of ["helm", "helmhist", "hvalues"] as const) {
      const seen = BINDINGS.filter((b) => b.ctx === ctx).flatMap((b) => b.keys);
      expect(new Set(seen).size).toBe(seen.length);
    }
  });
});

describe("helm routes", () => {
  it("round-trips the revision of a values view", () => {
    const r = parseRoute("/ns/default/helm/web/values", "?rev=3");
    expect(r).toMatchObject({ name: "web", view: "values", revision: 3 });
    expect(formatRoute(r!)).toBe("/ns/default/helm/web/values?rev=3");
    expect(formatRoute(parseRoute("/ns/default/helm/web/values")!)).toBe("/ns/default/helm/web/values");
  });
  it("rejects a bad revision", () => {
    for (const rev of ["0", "-1", "x", "01", "99999999"]) expect(parseRoute("/ns/default/helm/web/values", `?rev=${rev}`)).toBeNull();
  });
  it("ignores rev on other views", () => {
    expect(formatRoute(parseRoute("/ns/default/helm/web/history", "?rev=3")!)).toBe("/ns/default/helm/web/history");
  });
});

describe("helm status colours", () => {
  it.each([
    ["deployed", "st-ok"],
    ["superseded", "st-done"],
    ["uninstalled", "st-done"],
    ["failed", "st-err"],
    ["pending-upgrade", "st-warn"],
  ])("%s -> %s", (s, c) => {
    expect(statusClass(s)).toBe(c);
  });
});
