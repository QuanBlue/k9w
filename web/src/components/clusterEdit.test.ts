import { describe, expect, it } from "vitest";
import type { AdminCluster } from "../api";
import {
  CLUSTER_EDIT_TABS,
  dirtyStatusText,
  generalBody,
  generalFormOf,
  generalProblems,
  initialTabFor,
  partialSaveSummary,
  resolveTabId,
  saveFlashText,
  saveOrderFor,
  stepTab,
  tabIndexFromKey,
  visibleTabsFor,
  type ClusterEditExtraTab,
} from "./clusterEdit";

const remote: AdminCluster = {
  id: "prod",
  displayName: "Production",
  server: "https://prod:6443",
  authKind: "token",
  primary: false,
  status: "ok",
  mode: "impersonation",
  label: "PROD",
  color: "red",
  access: [],
};

const primary: AdminCluster = {
  id: "default",
  displayName: "Primary",
  server: "https://default:6443",
  primary: true,
  status: "ok",
  mode: "impersonation",
  access: [],
};

describe("clusterEdit pure helpers", () => {
  it("filters tabs by role and supports pluggable extra tabs (e.g. Alerts)", () => {
    expect(visibleTabsFor(remote, false).map((t) => t.id)).toEqual(["general", "access", "metrics", "debug"]);
    expect(visibleTabsFor(primary, false).map((t) => t.id)).toEqual(["general", "access", "metrics", "debug"]);
    expect(visibleTabsFor(remote, true).map((t) => t.id)).toEqual(["general", "access", "metrics", "debug"]);
    expect(visibleTabsFor(primary, true).map((t) => t.id)).toEqual(["general", "access", "metrics", "debug"]);

    const alertsTab: ClusterEditExtraTab = {
      id: "alerts",
      label: "Alerts",
      dirty: () => false,
      render: () => null,
    };
    const superOnlyExtra: ClusterEditExtraTab = {
      id: "alerts",
      label: "Alerts",
      visible: ({ restricted }) => !restricted,
      dirty: () => false,
      render: () => null,
    };
    expect(visibleTabsFor(remote, false, [alertsTab]).map((t) => t.id)).toEqual(["general", "access", "metrics", "debug", "alerts"]);
    expect(visibleTabsFor(remote, true, [superOnlyExtra]).map((t) => t.id)).toEqual(["general", "access", "metrics", "debug"]);
    expect(visibleTabsFor(remote, false, [superOnlyExtra]).map((t) => t.id)).toContain("alerts");
  });

  it("picks initial tab, resolves folded aliases, steps with wrapping, and maps digit keys", () => {
    const all = visibleTabsFor(remote, false);
    const restr = visibleTabsFor(remote, true);

    expect(initialTabFor(all, "metrics")).toBe("metrics");
    expect(initialTabFor(all, "debug")).toBe("debug");
    expect(initialTabFor(all, "look")).toBe("general");
    expect(initialTabFor(all, "rightsizing")).toBe("general");
    expect(initialTabFor(all, "traffic")).toBe("general");
    expect(initialTabFor(all, "ai")).toBe("general");
    expect(initialTabFor(all, "rbac", false)).toBe("access");
    expect(initialTabFor([...all, { id: "rbac", label: "RBAC" }], "rbac")).toBe("rbac");
    expect(initialTabFor(restr, "rbac", true)).toBe("general");
    expect(initialTabFor([], "metrics")).toBe("general");

    expect(stepTab(all, "general", 1)).toBe("access");
    expect(stepTab(all, "general", -1)).toBe("debug");
    expect(stepTab(all, "debug", 1)).toBe("general");
    expect(stepTab([], "general", 1)).toBe("general");

    expect(tabIndexFromKey("1", 4)).toBe(0);
    expect(tabIndexFromKey("4", 4)).toBe(3);
    expect(tabIndexFromKey("5", 4)).toBe(-1);
    expect(tabIndexFromKey("0", 4)).toBe(-1);
    expect(tabIndexFromKey("a", 4)).toBe(-1);
  });

  it("builds General form, validates without label/color, and builds General body for super-admin and restricted admin", () => {
    const f = generalFormOf(remote);
    expect(f.label).toBe("");
    expect(f.color).toBe("");
    expect(f.displayName).toBe("Production");

    expect(generalProblems(f, remote)).toEqual({});
    expect(generalProblems({ ...f, server: "https://other:6443" }, remote).token).toContain("enter the token again");

    expect(generalBody({ ...f, displayName: "  New  ", label: "IGNORED", color: "blue" }, true)).toEqual({ displayName: "New" });
    expect(generalBody({ ...f, displayName: "   " }, true)).toEqual({ displayName: undefined });

    const superBody = generalBody({ ...f, displayName: "Prod2", label: "IGNORED", color: "blue" }, false, true);
    expect(superBody.label).toBeUndefined();
    expect(superBody.color).toBeUndefined();
    expect(superBody.displayName).toBe("Prod2");
    expect(superBody.force).toBe(true);
  });

  it("orders saves safely for remote and primary clusters", () => {
    expect(saveOrderFor(["debug", "rightsizing", "access", "general", "look"], false)).toEqual(["general", "look", "rightsizing", "access", "debug"]);
    expect(saveOrderFor(["general", "debug", "access", "look", "metrics"], true)).toEqual(["look", "access", "metrics", "debug", "general"]);
    expect(saveOrderFor(["alerts", "general"], true)).toEqual(["alerts", "general"]);
    // Unknown future tab id still appended
    expect(saveOrderFor(["look", "custom" as never], false)).toEqual(["look", "custom"]);
  });

  it("formats dirty status, partial-save summaries, and flash messages", () => {
    expect(dirtyStatusText(0, false)).toBe("no changes");
    expect(dirtyStatusText(1, false)).toBe("1 tab changed");
    expect(dirtyStatusText(3, false)).toBe("3 tabs changed");
    expect(dirtyStatusText(2, true)).toBe("saving…");

    expect(partialSaveSummary(["General"], ["Access"])).toBe("Saved: General. Failed: Access — fix the error and save again.");
    expect(partialSaveSummary([], ["Access"])).toBe("Could not save Access.");
    expect(partialSaveSummary(["General"], [])).toBe("Saved: General.");
    expect(partialSaveSummary([], [])).toBe("");

    const labels = { ...Object.fromEntries(CLUSTER_EDIT_TABS.map((t) => [t.id, t.label])), look: "Label & colour", rightsizing: "Right-sizing", ai: "AI models" };
    expect(saveFlashText("prod", ["general"], labels)).toEqual({ text: "cluster prod saved", kind: "ok" });
    expect(saveFlashText("prod", ["access"], labels, { rbacStale: false })).toEqual({ text: "access to prod saved", kind: "ok" });
    expect(saveFlashText("prod", ["access"], labels, { rbacStale: true })).toEqual({
      text: "access to prod saved; its RBAC manifest is out of date: apply it on the cluster",
      kind: "warn",
    });
    expect(saveFlashText("prod", ["look"], labels)).toEqual({
      text: "header label of prod saved: it shows in the header within a minute",
      kind: "ok",
    });
    expect(saveFlashText("prod", ["metrics"], labels)).toEqual({ text: "metrics source of prod saved", kind: "ok" });
    expect(saveFlashText("prod", ["metrics"], labels, { metricsCleared: true })).toEqual({
      text: "metrics source of prod removed",
      kind: "ok",
    });
    expect(saveFlashText("prod", ["rightsizing"], labels, { sizingEnabled: true })).toEqual({
      text: "right-sizing for prod is on; reload the page if this is the active cluster",
      kind: "ok",
    });
    expect(saveFlashText("prod", ["rightsizing"], labels, { sizingEnabled: false }).text).toContain("right-sizing for prod is off");
    expect(saveFlashText("prod", ["traffic"], labels, { trafficEnabled: true })).toEqual({
      text: "traffic map for prod is on",
      kind: "ok",
    });
    expect(saveFlashText("prod", ["traffic"], labels, { trafficEnabled: false }).text).toContain("traffic map for prod is off");
    expect(saveFlashText("prod", ["ai"], labels)).toEqual({
      text: "AI assistant models of prod saved",
      kind: "ok",
    });
    expect(saveFlashText("prod", ["debug"], labels)).toEqual({
      text: "debug settings of prod saved",
      kind: "ok",
    });

    // Multi-tab flash and unknown label fallback
    expect(saveFlashText("prod", ["general", "access", "rightsizing"], labels, { rbacStale: true, sizingEnabled: true })).toEqual({
      text: "cluster prod saved (General, Access, Right-sizing); its RBAC manifest is out of date: apply it on the cluster; right-sizing is on",
      kind: "warn",
    });
    expect(saveFlashText("prod", ["alerts"], {})).toEqual({ text: "cluster prod saved (alerts)", kind: "ok" });
    expect(saveFlashText("prod", ["general", "rightsizing"], labels, { sizingEnabled: false })).toEqual({
      text: "cluster prod saved (General, Right-sizing); right-sizing is off",
      kind: "ok",
    });
  });
});

describe("cluster edit: tab fallbacks and the traffic flash", () => {
  const only = [{ id: "metrics" as const, label: "Metrics", shortcut: "m" }];

  it("lands on the first tab, or General when there is none, for a folded section without its tab", () => {
    expect(resolveTabId(only, "look")).toBe("metrics");
    expect(resolveTabId([], "traffic")).toBe("general");
    expect(resolveTabId([], "rbac")).toBe("general");
  });

  it("says the traffic map is off after it was saved off", () => {
    const flash = saveFlashText("prod", ["traffic", "metrics"], { traffic: "Traffic", metrics: "Metrics" }, { trafficEnabled: false });
    expect(flash.text).toBe("cluster prod saved (Traffic, Metrics); traffic map is off");
    const on = saveFlashText("prod", ["traffic", "metrics"], { traffic: "Traffic", metrics: "Metrics" }, { trafficEnabled: true });
    expect(on.text).toBe("cluster prod saved (Traffic, Metrics); traffic map is on");
  });
});
