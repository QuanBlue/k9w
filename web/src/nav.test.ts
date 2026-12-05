import { describe, expect, it } from "vitest";
import { parseCommand, completions } from "./command";
import { crumbsFor } from "./crumbs";
import { enterAction } from "./drill";
import { ownedFrame, ownerOf, resourceOfCrd, resourceOfKind, xrayable } from "./nav";
import { Registry } from "./resources";
import { deriveStack, formatRoute, parseRoute } from "./router";

const api = (group: string, resource: string, kind: string, namespaced = true, shortNames: string[] = []) => ({ group, version: "v1", resource, kind, namespaced, shortNames });
const reg = new Registry([
  api("", "pods", "Pod", true, ["po"]),
  api("", "secrets", "Secret"),
  api("apps", "deployments", "Deployment", true, ["deploy"]),
  api("apps", "replicasets", "ReplicaSet"),
  api("stable.example.com", "widgets", "Widget"),
]);

describe("owners and CRDs", () => {
  it("takes the controlling owner, else the first one", () => {
    const a = { apiVersion: "v1", kind: "A", name: "a" };
    const b = { apiVersion: "apps/v1", kind: "ReplicaSet", name: "b", controller: true };
    expect(ownerOf({ metadata: { ownerReferences: [a, b] } })).toBe(b);
    expect(ownerOf({ metadata: { ownerReferences: [a] } })).toBe(a);
    expect(ownerOf({ metadata: {} })).toBeUndefined();
  });

  it("finds the resource of a kind by its group", () => {
    expect(resourceOfKind(reg, { apiVersion: "apps/v1", kind: "ReplicaSet" })?.resource).toBe("replicasets");
    expect(resourceOfKind(reg, { apiVersion: "v1", kind: "Pod" })?.resource).toBe("pods");
    expect(resourceOfKind(reg, { apiVersion: "other.io/v1", kind: "ReplicaSet" })).toBeUndefined();
  });

  it("splits a CRD name into plural and group", () => {
    expect(resourceOfCrd(reg, "widgets.stable.example.com")?.kind).toBe("Widget");
    expect(resourceOfCrd(reg, "gadgets.stable.example.com")).toBeUndefined();
    expect(resourceOfCrd(reg, "widgets")).toBeUndefined();
  });

  it("opens Jobs from a CronJob and instances from a CRD", () => {
    expect(enterAction({ group: "batch", resource: "cronjobs" })).toBe("jobs");
    expect(enterAction({ group: "apiextensions.k8s.io", resource: "customresourcedefinitions" })).toBe("instances");
  });
});

describe("ownedFrame", () => {
  const row = (uid: string, ctl?: string) => ({ uid, ns: "n", name: uid, cells: [], ctl });
  it("keeps only the rows the owner controls", () => {
    expect(ownedFrame({ id: "1", t: "rows", rows: [row("a", "cj"), row("b", "x"), row("c")] }, "cj")).toMatchObject({ rows: [{ uid: "a" }] });
  });
  it("removes a row that is no longer controlled", () => {
    const f = ownedFrame({ id: "1", t: "diff", add: [row("n", "x")], upd: [row("a", "cj"), row("b", "x")], del: ["z"] }, "cj");
    expect(f).toMatchObject({ add: [], upd: [{ uid: "a" }], del: ["z", "b"] });
  });
  it("passes other frames", () => {
    const e = { id: "1", t: "err" as const, code: 403, message: "no" };
    expect(ownedFrame(e, "cj")).toBe(e);
  });
});

describe("xray routes and command", () => {
  it("has an xray only for workloads, pods and services", () => {
    expect(xrayable({ group: "apps", resource: "deployments" })).toBe(true);
    expect(xrayable({ group: "", resource: "secrets" })).toBe(false);
  });

  it("parses :xray", () => {
    expect(parseCommand("xray deploy", reg)).toMatchObject({ kind: "xray", res: { resource: "deployments" } });
    expect(parseCommand("xray deploy all", reg)).toMatchObject({ kind: "xray", ns: "" });
    expect(parseCommand("xray po shop", reg)).toMatchObject({ kind: "xray", ns: "shop" });
    for (const bad of ["xray", "xray secrets", "xray nothing", "xray deploy UPPER", "xray deploy a b"]) {
      expect(parseCommand(bad, reg), bad).toMatchObject({ kind: "error" });
    }
  });

  it("completes the resource, then the namespace", () => {
    expect(completions("xray de", reg, [])).toEqual(["xray deployments"]);
    expect(completions("xray deploy sh", reg, ["shop", "x"])).toEqual(["xray deploy shop"]);
  });

  it("round-trips the new routes", () => {
    for (const p of ["/ns/shop/cronjobs/nightly/jobs", "/ns/shop/deployments/web/xray", "/ns/_all/k9w-xray/deployments"]) {
      expect(formatRoute(parseRoute(p)!)).toBe(p);
    }
  });

  it("derives no parent for a whole-resource xray and names it in the crumbs", () => {
    const r = parseRoute("/ns/shop/k9w-xray/deployments")!;
    expect(deriveStack(r)).toEqual([]);
    expect(crumbsFor({ route: r, stack: [] }).map((c) => c.label)).toEqual(["xray", "deployments"]);
  });

  it("handles sparse diff frames in ownedFrame", () => {
    expect(ownedFrame({ id: "1", t: "diff" }, "u1")).toEqual({ id: "1", t: "diff", add: [], upd: [], del: [] });
  });
});
