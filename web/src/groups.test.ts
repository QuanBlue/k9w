import { describe, expect, it } from "vitest";
import { bindingSummary, buildTree, namespaceProblem, sortGroups } from "./groups";

describe("groups edge cases", () => {
  it("validates empty and overly long namespace names", () => {
    expect(namespaceProblem("")).toBe("");
    expect(namespaceProblem("a".repeat(64))).toBe("at most 63 characters");
  });

  it("deduplicates namespaces in bindingSummary", () => {
    expect(
      bindingSummary([
        { kind: "RoleBinding", name: "b1", role: "edit", namespace: "shop", managed: false },
        { kind: "RoleBinding", name: "b2", role: "edit", namespace: "shop", managed: false },
      ]),
    ).toBe("edit · ns shop");
  });

  it("skips unknown members and marks self in buildTree", () => {
    const rows = buildTree(
      [
        { username: "ann", groups: ["team"], self: true, totp: true, passkeys: 0, recoveryCodes: 4, locked: false, disabled: false },
        { username: "bob", groups: ["team"], self: false, totp: false, passkeys: 0, recoveryCodes: 0, locked: false, disabled: false },
      ],
      [{ name: "team", builtin: false, members: ["ann", "bob", "ghost"], bindings: [] }],
      new Set(),
    );
    expect(rows).toHaveLength(3);
    expect(rows[1]!.cells[0]).toBe("ann(*)");
    expect(rows[2]!.cells[2]).toBe("not set up");
  });

  it("covers validation, rbac preview, groupAccess/Status, treeRows, toggle/open, accessClass, and addableUsers", async () => {
    const {
      groupNameProblem,
      namespaceProblem,
      parseNamespaces,
      rbacObjectName,
      rbacPreview,
      groupAccess,
      groupStatus,
      treeRows,
      toggled,
      withOpen,
      accessClass,
      addableUsers,
      NO_BINDING,
      RBAC_UNKNOWN,
    } = await import("./groups");

    expect(groupNameProblem("")).toBe("");
    expect(groupNameProblem("a".repeat(65))).toContain("at most 64");
    expect(groupNameProblem("BAD!")).toContain("only a-z");
    expect(groupNameProblem("-bad")).toContain("start and end");
    expect(groupNameProblem("k9w:ops")).toBe("");

    expect(namespaceProblem("")).toBe("");
    expect(namespaceProblem("a".repeat(64))).toContain("at most 63");
    expect(namespaceProblem("BAD")).toContain("lowercase");
    expect(namespaceProblem("team-a")).toBe("");

    expect(parseNamespaces("team-a, team-b team-a")).toEqual(["team-a", "team-b"]);
    expect(rbacObjectName("k9w:ops")).toBe("k9w-group-k9w-ops");
    expect(rbacPreview("k9w:ops", "view", [])).toEqual(["ClusterRoleBinding k9w-group-k9w-ops → ClusterRole view"]);
    expect(rbacPreview("k9w:ops", "edit", ["dev", "qa"])).toEqual([
      "RoleBinding k9w-group-k9w-ops in dev → ClusterRole edit",
      "RoleBinding k9w-group-k9w-ops in qa → ClusterRole edit",
    ]);

    expect(groupAccess({ bindings: [], rbacError: "forbidden" })).toBe(`${RBAC_UNKNOWN}: forbidden`);
    expect(groupAccess({ bindings: [] })).toBe(NO_BINDING);
    expect(groupAccess({ bindings: [{ kind: "ClusterRoleBinding", role: "view", namespace: "", name: "b1", managed: false }] })).toBe("view · cluster");
    expect(groupAccess({ bindings: [{ kind: "ClusterRoleBinding", role: "cluster-admin", namespace: "", name: "b2", managed: false }, { kind: "RoleBinding", role: "edit", namespace: "dev", name: "b3", managed: false }] })).toBe("cluster-admin; edit · ns dev");
    expect(groupStatus({ bindings: [], rbacError: "err" })).toBe("RBAC error");
    expect(groupStatus({ bindings: [] })).toBe("No binding");
    expect(groupStatus({ bindings: [{ kind: "ClusterRoleBinding", role: "view", namespace: "", name: "b1", managed: false }] })).toBe("Bound");

    const tree = buildTree(
      [{ username: "bob", groups: ["team"], self: false, totp: true, passkeys: 0, recoveryCodes: 0, locked: false, disabled: false }],
      [
        { name: "team", builtin: false, members: ["bob"], bindings: [] },
        { name: "k9w:admin", builtin: true, members: ["bob"], bindings: [] },
      ],
      new Set(["k9w:admin"]),
    );
    const tr = treeRows(tree);
    expect(tr).toHaveLength(3);
    expect(tr[0]!.sortText).toEqual({ 0: "team" });
    expect(tr[1]!.parent).toBe(tr[0]!.uid);
    expect(tr[2]!.cells[0]).toContain("[built-in]");

    const s1 = toggled(new Set(), "g1");
    expect(s1.has("g1")).toBe(true);
    expect(toggled(s1, "g1").has("g1")).toBe(false);
    expect(withOpen(s1, "g1", true).has("g1")).toBe(false);
    expect(withOpen(new Set(), "g1", false).has("g1")).toBe(true);

    expect(accessClass(NO_BINDING)).toBe("oc-warn");
    expect(accessClass(`${RBAC_UNKNOWN}: x`)).toBe("grp-dim");
    expect(accessClass("view · cluster")).toBeUndefined();

    const users = [
      { username: "a", self: false, locked: false },
      { username: "b", self: true, locked: false },
      { username: "c", self: false, locked: true },
      { username: "d", self: false, locked: false },
    ] as any[];
    expect(addableUsers(users, { members: ["a"] }).map((u) => u.username)).toEqual(["d"]);

    const { chartGroups, CHART_ACCESS, lastMembers, sortGroupNames } = await import("./groups");
    expect(groupAccess({ bindings: [], chart: true })).toBe(CHART_ACCESS);
    expect(groupStatus({ bindings: [], chart: true })).toBe("Chart");
    expect(sortGroupNames(["k9w:editor", "k9w:super-admin", "k9w:viewer"])).toEqual(["k9w:viewer", "k9w:editor", "k9w:super-admin"]);
    const cgSorted = chartGroups([], ["k9w:super-admin", "custom-view", "k9w:viewer", "k9w:editor"]);
    expect(cgSorted.map((g) => g.name)).toEqual(["k9w:viewer", "custom-view", "k9w:editor", "k9w:super-admin"]);
    const treeSorted = buildTree(
      [],
      [
        { name: "k9w:super-admin", builtin: true, members: [], bindings: [] },
        { name: "admins", builtin: false, members: [], bindings: [{ name: "b1", kind: "ClusterRoleBinding", role: "cluster-admin", namespace: "", managed: true }] },
        { name: "devs", builtin: false, members: [], bindings: [{ name: "b2", kind: "ClusterRoleBinding", role: "edit", namespace: "", managed: true }] },
        { name: "k9w:editor", builtin: true, members: [], bindings: [] },
        { name: "readers", builtin: false, members: [], bindings: [{ name: "b3", kind: "ClusterRoleBinding", role: "view", namespace: "", managed: true }] },
        { name: "k9w:viewer", builtin: true, members: [], bindings: [] },
      ],
      new Set(),
    );
    expect(treeSorted.map((r) => r.uid)).toEqual([
      "g:k9w:viewer",
      "g:readers",
      "g:k9w:editor",
      "g:devs",
      "g:admins",
      "g:k9w:super-admin",
    ]);
    const cg = chartGroups(
      [
        { username: "ann", groups: ["ops"], self: false, totp: false, passkeys: 0, recoveryCodes: 0, locked: false, disabled: false },
        { username: "bob", groups: ["dev"], self: false, totp: false, passkeys: 0, recoveryCodes: 0, locked: false, disabled: false },
      ],
      ["ops", "empty"],
    );
    expect(cg).toEqual([
      { name: "ops", builtin: true, chart: true, bindings: [], members: ["ann"] },
      { name: "empty", builtin: true, chart: true, bindings: [], members: [] },
    ]);
    expect(
      sortGroups([
        { name: "k9w:super-admin", bindings: [] },
        { name: "k9w:cluster-admin", bindings: [] },
        { name: "team-admin", bindings: [{ name: "b", kind: "RoleBinding", role: "admin", namespace: "a", managed: true }] },
        { name: "k9w:viewer", bindings: [] },
      ]).map((g) => g.name),
    ).toEqual(["k9w:viewer", "team-admin", "k9w:cluster-admin", "k9w:super-admin"]);
    const parents: Record<string, string | undefined> = { g1: undefined, u1: "g1", u2: "g1", g2: undefined, u3: "g2" };
    expect([...lastMembers(["g1", "u1", "u2", "g2", "u3"], (k) => parents[k])]).toEqual(["u2", "u3"]);
  });
});
