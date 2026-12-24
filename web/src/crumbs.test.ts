import { describe, expect, it } from "vitest";
import { crumbsFor } from "./crumbs";

describe("crumbsFor", () => {
  it("formats special routes: bookmarks, overview, xray, cani, admin", () => {
    expect(crumbsFor({ route: { ns: "_", resource: "k9w-bookmarks" }, stack: [] })).toEqual([{ label: "bookmarks", at: -1 }]);
    expect(crumbsFor({ route: { ns: "_", resource: "overview" }, stack: [] })).toEqual([{ label: "overview", at: -1 }]);
    expect(crumbsFor({ route: { ns: "_", resource: "overview", name: "nodes" }, stack: [] })).toEqual([{ label: "nodes", at: -1 }]);
    expect(crumbsFor({ route: { ns: "default", resource: "k9w-xray" }, stack: [] })).toEqual([
      { label: "xray", at: -1 },
      { label: "", at: -1 },
    ]);
    expect(crumbsFor({ route: { ns: "default", resource: "k9w-xray", name: "pods" }, stack: [] }).map((c) => c.label)).toEqual(["xray", "pods"]);
    expect(crumbsFor({ route: { ns: "default", resource: "can-i" }, stack: [] }).map((c) => c.label)).toEqual(["can-i"]);
    expect(crumbsFor({ route: { ns: "default", resource: "can-i", name: "bob" }, stack: [] }).map((c) => c.label)).toEqual(["can-i", "bob"]);
    expect(crumbsFor({ route: { ns: "_", resource: "admin", name: "audit" }, stack: [] }).map((c) => c.label)).toEqual(["admin", "audit"]);
    expect(crumbsFor({ route: { ns: "_", resource: "k9w-profile", name: "security" }, stack: [] }).map((c) => c.label)).toEqual(["profile", "security"]);
    expect(crumbsFor({ route: { ns: "_", resource: "k9w-profile" }, stack: [] }).map((c) => c.label)).toEqual(["profile"]);
  });

  it("formats helm, logs, previous logs, all-container logs, shell, and containers drill-down", () => {
    expect(crumbsFor({ route: { ns: "shop", resource: "helm", name: "app", view: "describe" }, stack: [] }).map((c) => c.label)).toEqual(["app", "notes"]);
    expect(crumbsFor({ route: { ns: "shop", resource: "helm", name: "app", view: "yaml" }, stack: [] }).map((c) => c.label)).toEqual(["app", "manifest"]);
    expect(crumbsFor({ route: { ns: "shop", resource: "helm", name: "app", view: "values" }, stack: [] }).map((c) => c.label)).toEqual(["app", "values"]);
    expect(crumbsFor({ route: { ns: "shop", resource: "pods", name: "p1", view: "logs", previous: true }, stack: [] }).map((c) => c.label)).toEqual(["p1", "logs(previous)"]);
    expect(crumbsFor({ route: { ns: "shop", resource: "pods", name: "p1", view: "logs", container: "*" }, stack: [] }).map((c) => c.label)).toEqual(["p1", "logs(all)"]);
    expect(crumbsFor({ route: { ns: "shop", resource: "pods", name: "p1", view: "shell", container: "app" }, stack: [] }).map((c) => c.label)).toEqual(["p1", "app", "shell"]);
    expect(
      crumbsFor({
        route: { ns: "shop", resource: "pods", name: "p1", view: "logs", container: "app" },
        stack: ["/invalid", "/ns/shop/pods?sort=NAME", "/ns/shop/pods/p1/containers"],
      }),
    ).toEqual([
      { label: "pods", at: 1 },
      { label: "p1", at: 2 },
      { label: "containers", at: 2 },
      { label: "app", at: -1 },
      { label: "logs", at: -1 },
    ]);
    // Default view when view is omitted
    expect(crumbsFor({ route: { ns: "shop", resource: "pods", name: "p1" }, stack: [] }).map((c) => c.label)).toEqual(["p1", "describe"]);
    // Switching views on the same object elides the repeated object name
    expect(
      crumbsFor({
        route: { ns: "shop", resource: "pods", name: "p1", view: "edit" },
        stack: ["/ns/shop/pods", "/ns/shop/pods/p1/describe"],
      }),
    ).toEqual([
      { label: "pods", at: 0 },
      { label: "p1", at: 1 },
      { label: "describe", at: 1 },
      { label: "edit", at: -1 },
    ]);
  });
});

describe("statistics breadcrumbs under the admin pages", () => {
  const stats = (prevName: string | undefined, q = "") => {
    const prev = prevName === undefined ? "/ns/_/admin" : `/ns/_/admin/${prevName}`;
    return crumbsFor({ route: { ns: "_", resource: "admin", name: "stats", ...(q ? { stats: q } : {}) }, stack: [prev] }).map((c) => c.label);
  };

  it("does not repeat the words the parent already shows", () => {
    expect(stats(undefined)).toEqual(["admin", "stats"]);
    expect(stats("audit").slice(-2)).toEqual(["admin", "stats"]);
    expect(stats("stats")).toContain("overview");
    expect(stats("stats", "tab=users").slice(-1)).toEqual(["users"]);
  });
});
