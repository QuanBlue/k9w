import { describe, expect, it } from "vitest";
import { Registry } from "../resources";
import { cardRoute, toolLink } from "./links";
import type { Card } from "./wire";

const reg = new Registry([
  { group: "", version: "v1", resource: "pods", kind: "Pod", shortNames: ["po"], namespaced: true },
  { group: "", version: "v1", resource: "nodes", kind: "Node", namespaced: false },
  { group: "apps", version: "v1", resource: "deployments", kind: "Deployment", shortNames: ["deploy"], namespaced: true },
  { group: "helm.k9w.io", version: "v1", resource: "helm", kind: "HelmRelease", namespaced: true },
]);

describe("jumps from tool lines", () => {
  it("logs name no namespace, so they are not a link: it is never guessed", () => {
    expect(toolLink("logs api-7d9/app", reg)).toBeNull();
    expect(toolLink("logs api-7d9", reg)).toBeNull();
  });

  it("metrics lines name no single object, so they are not a link", () => {
    expect(toolLink("metrics pod_cpu in default/web-0 1h", reg)).toBeNull();
    expect(toolLink("metrics node_cpu on nodes/n1 6h", reg)).toBeNull();
  });

  it("yaml and describe of an object", () => {
    expect(toolLink("yaml deployment default/web", reg)!.route).toEqual({ ns: "default", resource: "deployments", name: "web", view: "yaml" });
    expect(toolLink("describe node n1", reg)!.route).toEqual({ ns: "_", resource: "nodes", name: "n1", view: "describe" });
    const l = toolLink("describe pod default/web-0", reg)!;
    expect([l.before, l.label, l.after]).toEqual(["describe pod ", "default/web-0", ""]);
  });

  it("helm releases open their history", () => {
    expect(toolLink("helm history prod/shop", reg)!.route).toEqual({ ns: "prod", resource: "helm", name: "shop", view: "history" });
    expect(toolLink("helm values prod/shop", reg)).not.toBeNull();
  });

  it("targets without one object have no link", () => {
    for (const t of ["pods in default", "resource kinds", "events in all namespaces", "node usage", "yaml pod web-0", "describe unknownkind default/x", "helm history shop"]) {
      expect(toolLink(t, reg), t).toBeNull();
    }
  });
});

describe("jumps from cards", () => {
  const card = (c: Partial<Card>): Pick<Card, "kind" | "gvr" | "namespace" | "name"> => ({ kind: "scale", gvr: "apps/v1/deployments", namespace: "default", name: "web", ...c });

  it("opens the object's describe view", () => {
    expect(cardRoute(card({}), reg)).toEqual({ ns: "default", resource: "deployments", name: "web", view: "describe" });
    expect(cardRoute(card({ gvr: "v1/nodes", namespace: "", name: "n1" }), reg)).toEqual({ ns: "_", resource: "nodes", name: "n1", view: "describe" });
  });

  it("a Helm rollback opens the release history", () => {
    expect(cardRoute(card({ kind: "helm_rollback", gvr: "", namespace: "prod", name: "shop" }), reg)).toEqual({ ns: "prod", resource: "helm", name: "shop", view: "history" });
  });

  it("gives nothing when the object cannot be placed", () => {
    expect(cardRoute(card({ gvr: "x/v1/unknowns" }), reg)).toBeNull();
    expect(cardRoute(card({ namespace: "" }), reg)).toBeNull();
    expect(cardRoute(card({ gvr: "junk" }), reg)).toBeNull();
  });
});

describe("links edge cases", () => {
  it("returns null for yaml/describe without object name and helm_rollback without release info", () => {
    const emptyReg = { list: [], resolve: () => undefined, byGroupResource: () => undefined } as any;
    expect(toolLink("yaml pod", emptyReg)).toBeNull();
    expect(cardRoute({ kind: "helm_rollback", gvr: "", namespace: "default", name: "rel" }, emptyReg)).toBeNull();
  });
});
