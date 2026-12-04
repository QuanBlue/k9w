import { describe, expect, it } from "vitest";
import type { AccessEntry, AdminCluster } from "./api";
import { accessCell, adminRows, allNamespacesRow, cleanTable, effective, grantsClusterAdmin, nameProblem, nsProblem, rbacCell, reachOf, reachSummary, reachText, restrictedNamespaces, roleLabel, tableProblem } from "./access";

const e = (subject: "user" | "group", name: string, role: AccessEntry["role"], namespaces: string[] = []): AccessEntry => ({ subject, name, role, namespaces });

describe("the checks of the access form", () => {
  it("accepts DNS-1123 namespaces only", () => {
    expect(nsProblem("team-a")).toBe("");
    expect(nsProblem("")).toBe("");
    for (const bad of ["Team", "-a", "a-", "a_b", "a.b", "x".repeat(64)]) expect(nsProblem(bad)).not.toBe("");
  });

  it("refuses the names the server refuses", () => {
    expect(nameProblem("user", "bob")).toBe("");
    expect(nameProblem("user", "a:b")).toMatch(/no ':'/);
    // assess-1 D4: k9w:admin has a row like any group; kubeadm: is reserved (authz-10).
    expect(nameProblem("group", "k9w:admin")).toBe("");
    expect(nameProblem("group", "kubeadm:cluster-admins")).toMatch(/reserved/);
    expect(nameProblem("group", "k9w:ns:a:viewer")).toMatch(/reserved/);
    expect(nameProblem("group", "system:masters")).toMatch(/reserved/);
    expect(nameProblem("group", "a,b")).toMatch(/commas/);
  });

  it("names the first problem of a table, row by row", () => {
    expect(tableProblem([e("user", "bob", "viewer"), e("group", "ops", "editor", ["a"])])).toBe("");
    expect(tableProblem([e("user", " ", "viewer")])).toMatch(/row 1: a name is required/);
    expect(tableProblem([e("user", "bob", "viewer"), e("user", "bob", "viewer")])).toMatch(/row 2: the same entry twice/);
    expect(tableProblem([e("user", "bob", "viewer", ["Bad"])])).toMatch(/row 1: namespace "Bad"/);
    expect(tableProblem([e("user", "bob", "custom")])).toMatch(/custom/);
    expect(tableProblem([e("group", "k9w:app-admin", "custom")])).toMatch(/no Kubernetes rights/);
    expect(tableProblem([{ ...e("user", "bob", "viewer", ["a"]), none: true }])).toMatch(/none/);
    expect(tableProblem([e("user", "bob", "viewer"), { ...e("user", "bob", "viewer"), none: true }])).toBe("");
  });

  it("keeps none on a row without namespaces only", () => {
    expect(cleanTable([{ ...e("user", "bob", "viewer"), none: true }])).toEqual([{ ...e("user", "bob", "viewer"), none: true }]);
    expect(cleanTable([{ ...e("user", "bob", "viewer", ["a"]), none: true }])).toEqual([e("user", "bob", "viewer", ["a"])]);
    expect(cleanTable([{ ...e("user", "bob", "viewer"), none: false }])).toEqual([e("user", "bob", "viewer")]);
  });

  it("warns of rows on all namespaces, the default admin row aside (assess-1 D3)", () => {
    expect(allNamespacesRow(e("group", "k9w:editor", "editor"))).toBe(true);
    expect(allNamespacesRow({ ...e("group", "k9w:editor", "editor"), none: true })).toBe(false);
    expect(allNamespacesRow(e("group", "k9w:editor", "editor", ["a"]))).toBe(false);
    expect(allNamespacesRow(e("group", "k9w:admin", "admin"))).toBe(false);
    expect(allNamespacesRow(e("group", "k9w:admin", "editor"))).toBe(true);
    expect(allNamespacesRow(e("group", "ops", "custom"))).toBe(false);
  });

  it("cleans a table: trimmed, namespaces unique and sorted", () => {
    expect(cleanTable([e("user", " bob ", "editor", ["b", " a", "b", ""])])).toEqual([e("user", "bob", "editor", ["a", "b"])]);
  });
});

describe("the cells", () => {
  it("says how many entries, and when the manifest is out of date", () => {
    expect(accessCell({ access: [] })).toBe("admins only");
    expect(accessCell({})).toBe("admins only");
    expect(accessCell({ access: [e("group", "k9w:admin", "admin")] })).toBe("admins only");
    expect(accessCell({ access: [e("user", "a", "viewer")] })).toBe("2 entries");
    expect(accessCell({ access: [e("group", "k9w:admin", "admin"), e("user", "a", "viewer"), e("user", "b", "viewer", ["x"]), { ...e("user", "c", "viewer"), none: true }] })).toBe(
      "4 entries (1 in namespaces, 1 without namespaces)",
    );
    expect(rbacCell({ rbacStale: true })).toBe("out of date");
    expect(rbacCell({})).toBe("ok");
  });
});

describe("what an account reaches", () => {
  const table = [e("group", "ops", "viewer"), e("user", "bob", "editor", ["team-a", "team-b"]), e("group", "dev", "admin", ["team-b"])];

  it("unions the entries of the user and its groups", () => {
    expect(reachOf(table, "bob", ["ops"])).toEqual({ role: "editor", all: true, ns: { "team-a": "editor", "team-b": "editor" } });
    expect(reachText(reachOf(table, "bob", ["ops"])!)).toBe("editor (all namespaces); editor in team-a, team-b");
    expect(reachText(reachOf(table, "al", ["dev"])!)).toBe("admin in team-b");
    expect(reachText(reachOf(table, "al", ["ops"])!)).toBe("viewer");
  });

  it("gives nothing to somebody unlisted, and everything to k9w:admin unless its row says otherwise", () => {
    expect(reachOf(table, "al", ["other"])).toBeUndefined();
    expect(reachOf([], "x", ["k9w:admin"])).toEqual({ role: "admin", all: true, ns: {} });
    // assess-1 D4: a k9w:admin row lowers it on this cluster.
    expect(reachOf([e("group", "k9w:admin", "viewer")], "x", ["k9w:admin"])).toEqual({ role: "viewer", all: true, ns: {} });
    // k9w:app-admin administers k9w, with no Kubernetes rights of its own.
    expect(reachOf([], "x", ["k9w:app-admin"])).toBeUndefined();
    expect(effective([e("user", "a", "viewer")])[0]).toEqual(e("group", "k9w:admin", "admin"));
  });

  it("gives nothing for a row without namespaces (assess-1 D3)", () => {
    expect(reachOf([{ ...e("group", "k9w:viewer", "viewer"), none: true }], "x", ["k9w:viewer"])).toBeUndefined();
  });

  it("summarises the clusters", () => {
    const cs = [{ id: "default", access: table }, { id: "prod", access: [] }] as unknown as AdminCluster[];
    expect(reachSummary(cs, "al", ["ops"])).toBe("default: viewer");
    expect(reachSummary(cs, "al", [])).toBe("no cluster");
  });
});

describe("the signed-in user", () => {
  it("is limited when no role covers every namespace", () => {
    expect(restrictedNamespaces({ role: "viewer", all: false, namespaces: ["a"] })).toEqual(["a"]);
    expect(restrictedNamespaces({ role: "viewer", all: true, namespaces: ["a"] })).toBeNull();
    expect(restrictedNamespaces(undefined)).toBeNull();
  });

  it("labels the role of a limited user only", () => {
    expect(roleLabel({ access: { role: "editor", all: false, namespaces: ["k9w-e2e"], nsRoles: { "k9w-e2e": "editor" } } })).toBe("editor in k9w-e2e");
    expect(roleLabel({ access: { role: "admin", all: true, namespaces: [] } })).toBe("");
    expect(roleLabel(null)).toBe("");
  });
});

describe("rows only a k9w:admin may change", () => {
  it("are every row but a viewer's and a \"none\" one", () => {
    expect(grantsClusterAdmin(e("user", "amy", "viewer"))).toBe(false);
    expect(grantsClusterAdmin(e("user", "amy", "viewer", ["kube-system"]))).toBe(false);
    expect(grantsClusterAdmin({ ...e("user", "amy", "admin"), none: true })).toBe(false);
    expect(grantsClusterAdmin(e("user", "amy", "editor", ["dev"]))).toBe(true);
    expect(grantsClusterAdmin(e("user", "amy", "admin", ["dev"]))).toBe(true);
    expect(grantsClusterAdmin(e("group", "ops", "custom"))).toBe(true);
  });
  it("compare tables by those rows alone", () => {
    const kept = e("user", "amy", "editor", ["dev"]);
    expect(adminRows([kept, e("user", "bob", "viewer")])).toBe(adminRows([kept]));
    expect(adminRows([kept])).not.toBe(adminRows([]));
    expect(adminRows([e("user", "amy", "editor", ["dev", "qa"])])).not.toBe(adminRows([kept]));
  });
});
