import { describe, expect, it } from "vitest";
import type { AccessEntry, AdminCluster } from "./api";
import { accessCell, cleanTable, nameProblem, nsProblem, rbacCell, reachOf, reachSummary, reachText, restrictedNamespaces, roleLabel, tableProblem } from "./access";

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
    expect(nameProblem("group", "k9w:admin")).toMatch(/fixed row/);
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
  });

  it("cleans a table: trimmed, namespaces unique and sorted", () => {
    expect(cleanTable([e("user", " bob ", "editor", ["b", " a", "b", ""])])).toEqual([e("user", "bob", "editor", ["a", "b"])]);
  });
});

describe("the cells", () => {
  it("says how many entries, and when the manifest is out of date", () => {
    expect(accessCell({ access: [] })).toBe("admins only");
    expect(accessCell({})).toBe("admins only");
    expect(accessCell({ access: [e("user", "a", "viewer")] })).toBe("1 entry");
    expect(accessCell({ access: [e("user", "a", "viewer"), e("user", "b", "viewer", ["x"])] })).toBe("2 entries (1 in namespaces)");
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

  it("gives nothing to somebody unlisted, and everything to k9w:admin", () => {
    expect(reachOf(table, "al", ["other"])).toBeUndefined();
    expect(reachOf([], "x", ["k9w:admin"])).toEqual({ role: "admin", all: true, ns: {} });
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
