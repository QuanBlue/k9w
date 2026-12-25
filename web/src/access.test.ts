import { describe, expect, it } from "vitest";
import type { AccessEntry, AdminCluster } from "./api";
import { accessCell, adminRows, allNamespacesRow, cleanTable, delegable, effective, grantsClusterAdmin, nameProblem, nsProblem, rbacCell, accessNamespacesSnippet, ADMIN_GROUP, canAdministerCluster, isClusterLevelAdmin, reachOf, reachSummary, reachText, restrictedNamespaces, roleLabel, tableProblem } from "./access";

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
    // assess-1 D4: k9w:super-admin has a row like any group; kubeadm: is reserved (authz-10).
    expect(nameProblem("group", "k9w:super-admin")).toBe("");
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
    // The names of older releases and the group k9w sends for a cluster admin name no row.
    expect(tableProblem([e("group", "k9w:app-admin", "viewer")])).toMatch(/reserved.*older release/);
    expect(tableProblem([e("group", "k9w:admin", "admin")])).toMatch(/reserved.*older release/);
    expect(tableProblem([e("group", "k9w:cluster-admin", "viewer")])).toMatch(/reserved/);
    // A k9w cluster admin is on all namespaces.
    expect(tableProblem([e("user", "pat", "cluster-admin")])).toBe("");
    expect(tableProblem([e("group", "ops", "cluster-admin")])).toBe("");
    expect(tableProblem([e("user", "pat", "cluster-admin", ["a"])])).toMatch(/all namespaces/);
    expect(tableProblem([{ ...e("user", "pat", "cluster-admin"), none: true }])).toMatch(/all namespaces/);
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
    expect(allNamespacesRow(e("group", "k9w:super-admin", "admin"))).toBe(false);
    expect(allNamespacesRow(e("group", "k9w:super-admin", "editor"))).toBe(true);
    expect(allNamespacesRow(e("user", "pat", "cluster-admin"))).toBe(false);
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
    expect(accessCell({ access: [e("group", "k9w:super-admin", "admin")] })).toBe("admins only");
    expect(accessCell({ access: [e("user", "a", "viewer")] })).toBe("2 entries");
    expect(accessCell({ access: [e("group", "k9w:super-admin", "admin"), e("user", "a", "viewer"), e("user", "b", "viewer", ["x"]), { ...e("user", "c", "viewer"), none: true }] })).toBe(
      "4 entries (1 in namespaces, 1 without namespaces)",
    );
    expect(rbacCell({ rbacStale: true })).toBe("out of date");
    expect(rbacCell({})).toBe("ok");
  });
});

describe("what an account reaches", () => {
  const table = [e("group", "ops", "viewer"), e("user", "bob", "editor", ["team-a", "team-b"]), e("group", "dev", "admin", ["team-b"])];

  it("lets the entry of the user win over those of its groups, but for administering", () => {
    expect(reachOf(table, "bob", ["ops", "dev"])).toEqual({ role: "editor", all: false, ns: { "team-a": "editor", "team-b": "editor" } });
    expect(reachText(reachOf(table, "bob", ["k9w:super-admin"])!)).toBe("admin (all namespaces); editor in team-a, team-b");
    expect(reachOf([...table, e("group", "boss", "cluster-admin")], "bob", ["boss"])?.role).toBe("cluster-admin");
    expect(reachOf([...table, { ...e("user", "al", "viewer"), none: true }], "al", ["ops"])).toBeUndefined();
  });

  it("unions the entries of the groups of an account no entry names", () => {
    expect(reachText(reachOf(table, "al", ["ops", "dev"])!)).toBe("admin (all namespaces); admin in team-b");
    expect(reachText(reachOf(table, "al", ["dev"])!)).toBe("admin in team-b");
    expect(reachText(reachOf(table, "al", ["ops"])!)).toBe("viewer");
  });

  it("gives nothing to somebody unlisted, and everything to k9w:super-admin unless its row says otherwise", () => {
    expect(reachOf(table, "al", ["other"])).toBeUndefined();
    expect(reachOf([], "x", ["k9w:super-admin"])).toEqual({ role: "admin", all: true, ns: {} });
    // assess-1 D4: a k9w:super-admin row lowers it on this cluster.
    expect(reachOf([e("group", "k9w:super-admin", "viewer")], "x", ["k9w:super-admin"])).toEqual({ role: "viewer", all: true, ns: {} });
    // The old name is nobody.
    expect(reachOf([], "x", ["k9w:admin"])).toBeUndefined();
    expect(effective([e("user", "a", "viewer")])[0]).toEqual(e("group", "k9w:super-admin", "admin"));
    // A k9w cluster admin, named as such.
    const ca = reachOf([e("user", "pat", "cluster-admin")], "pat", []);
    expect(ca).toEqual({ role: "cluster-admin", all: true, ns: {} });
    expect(reachText(ca!)).toBe("k9w cluster admin");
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

describe("rows only a k9w:super-admin may change", () => {
  it("are every row but a user's viewer or editor in listed namespaces (not kube-system) and a user's \"none\" one", () => {
    expect(delegable(e("user", "amy", "viewer", ["dev"]))).toBe(true);
    expect(delegable(e("user", "amy", "editor", ["dev", "qa"]))).toBe(true);
    expect(delegable({ ...e("user", "amy", "viewer"), none: true })).toBe(true);
    expect(grantsClusterAdmin(e("user", "amy", "viewer"))).toBe(true);
    expect(grantsClusterAdmin(e("user", "amy", "viewer", ["kube-system"]))).toBe(true);
    expect(grantsClusterAdmin(e("user", "amy", "editor", ["dev", "kube-system"]))).toBe(true);
    expect(grantsClusterAdmin(e("user", "amy", "admin", ["dev"]))).toBe(true);
    expect(grantsClusterAdmin(e("user", "amy", "cluster-admin"))).toBe(true);
    expect(grantsClusterAdmin(e("group", "ops", "viewer", ["dev"]))).toBe(true);
    expect(grantsClusterAdmin(e("group", "ops", "custom"))).toBe(true);
  });
  it("compare tables by those rows alone", () => {
    const kept = e("user", "amy", "admin", ["dev"]);
    expect(adminRows([kept, e("user", "bob", "viewer", ["dev"])])).toBe(adminRows([kept]));
    expect(adminRows([kept])).not.toBe(adminRows([]));
    expect(adminRows([e("user", "amy", "admin", ["dev", "qa"])])).not.toBe(adminRows([kept]));
  });

  it("groupReachSummary, nsCeiling, and ceilingProblem cover all ceiling and role combinations", async () => {
    const { groupReachSummary, nsCeiling, ceilingProblem } = await import("./access");
    expect(groupReachSummary([], "ops")).toBe("no cluster");
    expect(
      groupReachSummary(
        [
          { id: "c1", access: [e("group", "ops", "editor", ["dev"])] } as any,
          { id: "c2", access: [e("user", "amy", "admin")] } as any,
          { id: "c3" } as any,
        ],
        "ops",
      ),
    ).toBe("c1: editor in dev");

    const ceil = { known: true, listed: true, wide: "viewer" as const, namespaces: [{ name: "dev", max: "editor" as const }, { name: "bad", max: "none" as any }], hidden: 0 };
    expect(nsCeiling(ceil, "dev")).toBe(2);
    expect(nsCeiling(ceil, "other")).toBe(1);
    expect(ceilingProblem(undefined, "admin", [])).toBe("");
    expect(ceilingProblem(ceil, "admin", [], true)).toBe("");
    expect(ceilingProblem({ ...ceil, known: false }, "viewer", [])).toContain("not known yet");
    expect(ceilingProblem(ceil, "custom", ["dev"])).toContain("impersonation");
    expect(ceilingProblem(ceil, "viewer", [])).toBe("");
    expect(ceilingProblem({ ...ceil, wide: "none" }, "viewer", [])).toContain("no right on all namespaces");
    expect(ceilingProblem({ ...ceil, wide: "viewer" }, "editor", [])).toContain("can only read");
    expect(ceilingProblem({ ...ceil, wide: "editor" }, "admin", [])).toContain("can read and edit");
    expect(ceilingProblem({ ...ceil, wide: "cluster-admin" }, "admin", [])).toContain("can administer namespaces");
    expect(ceilingProblem({ ...ceil, wide: "admin" }, "admin", [])).toBe("");
    expect(ceilingProblem(ceil, "editor", ["dev"])).toBe("");
    expect(ceilingProblem(ceil, "admin", ["dev", "bad"])).toContain("in dev");
    expect(ceilingProblem(ceil, "admin", ["dev", "bad"])).toContain("cannot read in bad");

    // Additional edge cases: max lengths, nsText, single entry, unknown ranks, none-only group row
    const { MAX_ENTRIES, MAX_NAMESPACES, nameProblem, tableProblem, nsText, accessCell, reachOf, reachText } = await import("./access");
    expect(nameProblem("user", "a".repeat(129))).toContain("at most 128");
    const many = Array.from({ length: MAX_ENTRIES + 1 }, (_, i) => e("user", `u${i}`, "viewer"));
    expect(tableProblem(many)).toContain(`at most ${MAX_ENTRIES}`);
    expect(tableProblem([e("user", "bad:user", "viewer")])).toContain("row 1:");
    expect(tableProblem([e("user", "amy", "viewer", Array.from({ length: MAX_NAMESPACES + 1 }, (_, i) => `ns-${i}`))])).toContain(`at most ${MAX_NAMESPACES}`);
    expect(nsText([], false)).toBe("all");
    expect(nsText([], true)).toBe("none");
    expect(nsText(["a", "b"])).toBe("a, b");
    expect(accessCell({ access: [{ subject: "group", name: "k9w:super-admin", role: "viewer", namespaces: [] }] })).toBe("1 entry");
    expect(groupReachSummary([{ id: "c4", access: [{ subject: "group", name: "ops", role: "viewer", namespaces: [], none: true }] } as any], "ops")).toBe("no cluster");
    expect(reachOf([{ subject: "user", name: "amy", role: "unknown" as any, namespaces: ["dev"] }], "amy", [])?.ns).toEqual({});
    expect(reachText({ role: "viewer", all: false, ns: { a: "unknown" as any, b: "viewer" } })).toContain("viewer in b");
    // a role it does not rank sorts last, on either side of the comparison
    expect(reachText({ role: "viewer", all: false, ns: { b: "viewer", a: "unknown" as any, c: "editor" } })).toBe("editor in c; viewer in b; unknown in a");
    expect(nsCeiling({ ...ceil, wide: "unknown" as any }, "other")).toBe(0);
    expect(ceilingProblem({ ...ceil, wide: "unknown" as any }, "unknown" as any, [])).toContain("no right");
    expect(ceilingProblem(ceil, "unknown" as any, ["dev"])).toContain("in dev");
  });

  it("evaluates cluster-level admin and debug permissions per role and flags", async () => {
    const { canDebugNode, canDebugPod, isClusterLevelAdmin } = await import("./access");
    const dbg = { enabled: true, node: true, images: [{ image: "busybox:1.36", description: "basic shell tools" }], profiles: ["general" as const] };
    const feats = { readOnly: false, secretReveal: false, portForward: false, exec: true, debug: dbg };

    expect(isClusterLevelAdmin(null)).toBe(false);
    expect(isClusterLevelAdmin({ mode: "dev" })).toBe(true);
    expect(isClusterLevelAdmin({ mode: "local", superAdmin: true })).toBe(true);
    expect(isClusterLevelAdmin({ mode: "local", groups: ["k9w:super-admin"] })).toBe(true);
    expect(isClusterLevelAdmin({ mode: "local", adminClusters: ["prod"], clusterId: "prod" })).toBe(true);
    expect(isClusterLevelAdmin({ mode: "local", adminClusters: ["prod"], clusterId: "dev" })).toBe(false);
    expect(isClusterLevelAdmin({ mode: "local", access: { role: "cluster-admin", all: true, namespaces: [] } })).toBe(true);
    expect(isClusterLevelAdmin({ mode: "local", access: { role: "admin", all: true, namespaces: [] } })).toBe(true);
    expect(isClusterLevelAdmin({ mode: "local", access: { role: "admin", all: false, namespaces: ["a"] } })).toBe(false);
    expect(isClusterLevelAdmin({ mode: "local", access: { role: "editor", all: true, namespaces: [] } })).toBe(false);

    expect(canDebugPod({ features: feats, access: { role: "editor", all: true, namespaces: [] } }, "dev")).toBe(true);
    expect(canDebugPod({ features: feats, access: { role: "viewer", all: true, namespaces: [] } }, "dev")).toBe(false);
    expect(canDebugPod({ features: feats, access: { role: "editor", all: false, namespaces: ["a", "b"], nsRoles: { a: "viewer", b: "editor" } } }, "a")).toBe(false);
    expect(canDebugPod({ features: feats, access: { role: "editor", all: false, namespaces: ["a", "b"], nsRoles: { a: "viewer", b: "editor" } } }, "b")).toBe(true);
    expect(canDebugPod({ features: { ...feats, exec: false } })).toBe(false);
    expect(canDebugPod({ features: { ...feats, debug: { ...dbg, enabled: false } } })).toBe(false);

    expect(canDebugNode({ features: feats, mode: "local", access: { role: "admin", all: true, namespaces: [] } })).toBe(true);
    expect(canDebugNode({ features: feats, mode: "local", access: { role: "cluster-admin", all: true, namespaces: [] } })).toBe(true);
    expect(canDebugNode({ features: feats, mode: "local", access: { role: "editor", all: true, namespaces: [] } })).toBe(false);
    expect(canDebugNode({ features: { ...feats, debug: { ...dbg, node: false } }, mode: "dev" })).toBe(false);
    expect(canDebugNode({ features: { ...feats, debug: { ...dbg, enabled: false } }, mode: "dev" })).toBe(false);
  });
});

describe("an account the server describes without a cluster id or super-admin flag", () => {
  it("is judged against the primary cluster", () => {
    expect(isClusterLevelAdmin({ mode: "local", adminClusters: ["default"] })).toBe(true);
    expect(isClusterLevelAdmin({ mode: "local", adminClusters: ["prod"] })).toBe(false);
    expect(canAdministerCluster({ mode: "local", adminClusters: ["default"] })).toBe(true);
    expect(canAdministerCluster({ mode: "local", adminClusters: ["prod"] })).toBe(false);
  });

  it("is a super-admin by its group", () => {
    expect(isClusterLevelAdmin({ mode: "local", groups: [ADMIN_GROUP] })).toBe(true);
    expect(canAdministerCluster({ mode: "local", groups: [ADMIN_GROUP] }, "prod")).toBe(true);
  });

  it("lists blank and repeated namespaces once in the Helm snippet", () => {
    const yaml = accessNamespacesSnippet(["a", " a ", "  "], ["b", "a"]);
    expect(yaml.match(/\ba\b/g)).toHaveLength(1);
    expect(yaml.match(/\bb\b/g)).toHaveLength(1);
  });
});
