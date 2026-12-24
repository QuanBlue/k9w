import { describe, expect, it } from "vitest";
import { createComponent, createNode, findAll, render, textOf } from "../test/renderer";
import { settingSourceBadge, SourceBadge, sourceBadgeClass, sourceBadgeLabel, sourceBadgeTip } from "./SourceBadge";

describe("SourceBadge", () => {
  it("maps SettingSource + readOnly to canonical five-state model", () => {
    expect(settingSourceBadge("helm", { readOnly: true, inCluster: true })).toEqual({ state: "locked" });
    expect(settingSourceBadge("default", { readOnly: true, inCluster: true })).toEqual({ state: "locked" });
    expect(settingSourceBadge("flag", { readOnly: true, inCluster: false })).toEqual({ state: "locked", localKind: "flag" });
    expect(settingSourceBadge("env", { readOnly: true, inCluster: false })).toEqual({ state: "locked", localKind: "env" });
    expect(settingSourceBadge("helm", { readOnly: false, inCluster: true })).toEqual({ state: "helm", localKind: "file" });
    expect(settingSourceBadge("web", { readOnly: false, inCluster: true })).toEqual({ state: "override" });
    expect(settingSourceBadge("default", { readOnly: false, inCluster: true })).toEqual({ state: "default" });
  });

  it("produces expected labels, CSS classes, and tooltips for all 5 states in-cluster and locally", () => {
    // 1. Locked
    expect(sourceBadgeLabel({ state: "locked", inCluster: true })).toBe("🔒 Helm");
    expect(sourceBadgeClass({ state: "locked", inCluster: true })).toBe("set-src set-src-helm set-src-locked");
    expect(sourceBadgeTip({ state: "locked", inCluster: true, helmKey: "alerts.mattermostCompatible.clusters.default.apiUrl" }))
      .toContain("helm upgrade --set alerts.mattermostCompatible.clusters.default.apiUrl=…");

    expect(sourceBadgeLabel({ state: "locked", inCluster: false, localKind: "env" })).toBe("🔒 env");
    expect(sourceBadgeClass({ state: "locked", inCluster: false, localKind: "env" })).toBe("set-src set-src-env set-src-locked");

    // 2. Helm / deployment default
    expect(sourceBadgeLabel({ state: "helm", inCluster: true })).toBe("Helm");
    expect(sourceBadgeClass({ state: "helm", inCluster: true })).toBe("set-src set-src-helm");
    expect(sourceBadgeTip({ state: "helm", inCluster: true, helmKey: "ai.config", secretName: "k9w-ai" }))
      .toBe("Set by Helm (ai.config): the console cannot change it. Change with helm upgrade --set ai.config=…");
    expect(sourceBadgeTip({ state: "helm", inCluster: false, localKind: "flag" })).toBe("Set by a command-line flag: the console cannot change it. Update the flag and restart k9w.");
    expect(sourceBadgeLabel({ state: "helm", inCluster: false, localKind: "file" })).toBe("file");

    // 3. Console override
    expect(sourceBadgeLabel({ state: "override", inCluster: true })).toBe("override");
    expect(sourceBadgeClass({ state: "override", inCluster: true })).toBe("set-src set-src-web");
    expect(sourceBadgeTip({ state: "override", inCluster: true, secretName: "k9w-settings", baselineValue: "off" }))
      .toContain("shadows Helm: off");
    expect(sourceBadgeLabel({ state: "override", inCluster: false })).toBe("web");

    // 4. Console-only
    expect(sourceBadgeLabel({ state: "console", inCluster: true })).toBe("console");
    expect(sourceBadgeClass({ state: "console", inCluster: true })).toBe("set-src set-src-console");
    expect(sourceBadgeTip({ state: "console", inCluster: true, secretName: "k9w-alerts" }))
      .toBe("Created in the k9w console (stored in Secret k9w-alerts).");

    // 5. Built-in default
    expect(sourceBadgeLabel({ state: "default", inCluster: true })).toBe("default");
    expect(sourceBadgeClass({ state: "default", inCluster: true })).toBe("set-src");
    expect(sourceBadgeTip({ state: "default", inCluster: true })).toBe("Built-in k9w default.");
  });

  it("renders badge, optional baseline subtext, and InfoTip ⓘ button", () => {
    const root = createNode("div");
    const dispose = render(
      () =>
        createComponent(SourceBadge as any, {
          state: "override",
          inCluster: true,
          secretName: "k9w-clusters",
          baselineValue: "on",
          showBaseline: true,
          data: { "data-test-badge": "yes" },
        }) as any,
      root,
    );
    try {
      const spans = findAll(root, "span");
      const badge = spans.find((s) => s.props["data-test-badge"] === "yes")!;
      expect(badge).toBeDefined();
      expect(badge.props["data-source-state"]).toBe("override");
      expect(textOf(badge)).toBe("override");
      expect(textOf(root)).toContain("Helm: on");
      // Includes InfoTip ⓘ trigger button and tooltip
      const btns = findAll(root, "button");
      expect(btns.some((b) => String(b.props.class ?? "").includes("info-tip-btn"))).toBe(true);
      const tip = findAll(root, "div").find((d) => d.props.role === "tooltip")!;
      expect(textOf(tip)).toContain("Secret k9w-clusters");
    } finally {
      dispose();
    }
  });
});

describe("SourceBadge without a Secret or a local kind", () => {
  it("leaves the Secret out of the override tip", () => {
    const tip = sourceBadgeTip({ state: "override", inCluster: true });
    expect(tip).toBe("Console override. Future helm upgrades will not change this until reset.");
  });

  it("calls a local baseline the file's", () => {
    const root = createNode("root");
    const dispose = render(() => createComponent(SourceBadge as any, { state: "override", inCluster: false, showBaseline: true, baselineValue: "on", showTip: false }) as any, root);
    expect(textOf(findAll(root, "span").find((s) => s.props.class === "src-badge-base")!)).toBe("file: on");
    dispose();
  });
});
