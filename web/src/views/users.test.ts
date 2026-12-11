import { describe, expect, it } from "vitest";
import { isAdmin, isClusterAdmin, isSuperAdmin, type AdminGroup, type AdminUser, type Me } from "../api";
import { parseCommand } from "../command";
import { oneRole, usernameProblem } from "../components/AccountDialogs";
import { keyMatches, keyText, menuOrder, rowLabel, stepCursor } from "../components/EditModal";
import { CLUSTER_COLS } from "../clusters";
import { CLUSTER_COLUMNS, CLUSTER_PAGES, columnMatches, pageOfColumn, USER_COLUMNS, type GColumn } from "../glossary";
import {
  accessClass,
  addableUsers,
  bindingSummary,
  buildTree,
  groupAccess,
  groupNameProblem,
  groupStatus,
  lastMembers,
  namespaceProblem,
  parseNamespaces,
  rbacPreview,
  toggled,
  TREE_COLS,
  treeRows,
  withOpen,
} from "../groups";
import { Registry } from "../resources";
import { DISCOVERY } from "../test/fixtures";
import { signInLine, userRows, userStatus, USERS_COLS } from "./UsersView";

const u = (o: Partial<AdminUser>): AdminUser => ({ username: "alice", groups: ["k9w:viewer"], totp: true, passkeys: 0, recoveryCodes: 10, disabled: false, ...o });

describe("users view", () => {
  it("says what an account can do now", () => {
    expect(userStatus(u({}))).toBe("Active");
    expect(userStatus(u({ totp: false }))).toBe("Pending 2FA");
    expect(userStatus(u({ totp: false, passkeys: 1 }))).toBe("Active");
    expect(userRows([u({ totp: false, passkeys: 2 })])[0]!.cells[2]).toBe("enrolled");
    expect(userRows([u({ totp: false })])[0]!.cells[2]).toBe("not set up");
    expect(userStatus(u({ disabled: true, totp: false }))).toBe("Disabled");
  });

  it("makes one row per account, the own one marked, keyed by the plain name", () => {
    const rows = userRows([u({}), u({ username: "root", groups: ["k9w:super-admin", "k9w:viewer"], self: true, recoveryCodes: 8 })]);
    expect(rows.map((r) => [r.name, r.cells])).toEqual([
      ["alice", ["alice", "k9w:viewer", "enrolled", 10, "Active"]],
      ["root", ["root(*)", "k9w:super-admin,k9w:viewer", "enrolled", 8, "Active"]],
    ]);
  });

  it("shows the sign-in waits in the status and the bar", () => {
    expect(userRows([u({})], new Set(["alice"]))[0]!.cells[4]).toBe("Active, sign-in wait");
    expect(signInLine(null)).toBe("");
    const now = Date.parse("2026-12-03T10:00:00Z");
    const line = signInLine(
      {
        delayed: [
          { username: "alice", until: "2026-12-03T10:05:00Z", addresses: 2, devices: 0, overCap: false, failures: 4 },
          { username: "bob", addresses: 0, devices: 1, overCap: true, capUntil: "2026-12-03T10:00:30Z", failures: 31 },
        ],
        unknownNames: 3,
        cap: 30,
        capPer: "1h0m0s",
      },
      now,
    );
    expect(line).toBe(
      "Sign-in waits: alice (2 addresses, 5 min left); bob (1 known device, over 30 failures per hour: new devices wait 30 s); 3 names that are not accounts. u clears the waits of the account under the cursor.",
    );
    expect(signInLine({ delayed: [], unknownNames: 0, cap: 30, capPer: "1h0m0s" })).toBe("");
  });

  it("checks usernames like the server", () => {
    expect(usernameProblem("")).toBe("");
    expect(usernameProblem("bob.smith-2")).toBe("");
    expect(usernameProblem("Bob")).toMatch(/only a-z/);
    expect(usernameProblem("-bob")).toMatch(/start and end/);
    expect(usernameProblem("bob.")).toMatch(/start and end/);
    expect(usernameProblem("a".repeat(65))).toMatch(/64/);
  });

  it("is for admins in local mode only", () => {
    const me = (mode: "dev" | "local", groups: string[]) => ({ username: "x", groups, mode, features: {}, csrfToken: "" }) as unknown as Me;
    expect(isAdmin(me("local", ["k9w:super-admin"]))).toBe(true);
    expect(isAdmin(me("local", ["k9w:viewer"]))).toBe(false);
    expect(isAdmin(me("dev", ["k9w:super-admin"]))).toBe(false);
    // A k9w cluster admin opens the console, not as a super-admin; the server's word wins over the groups.
    const ca = { ...me("local", []), adminClusters: ["prod"] } as Me;
    expect([isAdmin(ca), isSuperAdmin(ca), isClusterAdmin(ca)]).toEqual([true, false, true]);
    expect(isSuperAdmin({ ...me("local", ["k9w:super-admin"]), superAdmin: false } as Me)).toBe(false);
    expect(isClusterAdmin({ ...me("local", ["k9w:super-admin"]), adminClusters: ["prod"] } as Me)).toBe(false);
    // The old name is not an administrator.
    expect(isAdmin(me("local", ["k9w:admin"]))).toBe(false);
  });

  it("parses :users and :passwd (:users opens the Users section of the admin console)", () => {
    const reg = new Registry(DISCOVERY);
    for (const c of ["users", "accounts", "admin"]) expect(parseCommand(c, reg)).toEqual({ kind: "admin", section: "users" });
    for (const c of ["passwd", "password"]) expect(parseCommand(c, reg)).toEqual({ kind: "passwd" });
    for (const c of ["passkeys", "passkey", ":PassKeys"]) expect(parseCommand(c, reg)).toEqual({ kind: "passkeys" });
    expect(parseCommand("passkeys add", reg)).toEqual({ kind: "error", message: "usage: :passkeys" });
  });

  it("builds the groups tree: groups ascending by privilege, members sorted, a user under each of its groups", () => {
    const users = [u({ username: "bob", groups: ["k9w:editor", "k9w:viewer"] }), u({ username: "alice", groups: ["k9w:editor"], self: true })];
    const gs: AdminGroup[] = [
      { name: "k9w:editor", builtin: true, members: ["bob", "alice"], bindings: [{ kind: "ClusterRoleBinding", name: "x", role: "edit", namespace: "", managed: false }] },
      { name: "k9w:viewer", builtin: true, members: ["bob"], bindings: [] },
      { name: "team:a", builtin: false, members: [], bindings: [], rbacError: "forbidden" },
    ];
    const tree = buildTree(users, gs, new Set());
    expect(tree.map((t) => t.uid)).toEqual(["g:k9w:viewer", "u:k9w:viewer/bob", "g:team:a", "g:k9w:editor", "u:k9w:editor/alice", "u:k9w:editor/bob"]);
    expect(tree[0]!.cells.slice(1)).toEqual(["⚠ no RBAC binding", "", "", "No binding"]);
    expect(tree[2]!.cells).toEqual(["▾ team:a (0)", "RBAC unknown: forbidden", "", "", "RBAC error"]);
    expect(tree[3]!.cells).toEqual(["▾ k9w:editor (2) [built-in]", "edit · cluster", "", "", "Bound"]);
    expect(tree[4]!.cells[0]).toBe("alice(*)");
    // the table order is the tree order
    const rows = treeRows(tree);
    expect(rows.map((r) => r.name)).toEqual(["0000.00000", "0000.00001", "0001.00000", "0002.00000", "0002.00001", "0002.00002"]);
    expect(rows.map((r) => r.name)).toEqual([...rows.map((r) => r.name)].sort());
    // collapsed groups hide their users
    const folded = buildTree(users, gs, new Set(["k9w:editor"]));
    expect(folded.map((t) => t.uid)).toEqual(["g:k9w:viewer", "u:k9w:viewer/bob", "g:team:a", "g:k9w:editor"]);
    expect(folded[3]!.cells[0]).toBe("▸ k9w:editor (2) [built-in]");
  });

  it("keeps the fold state as a set of collapsed group names", () => {
    const none = new Set<string>();
    const one = toggled(none, "a");
    expect([...one]).toEqual(["a"]);
    expect(none.size).toBe(0);
    expect(toggled(one, "a").size).toBe(0);
    expect([...withOpen(one, "a", true)]).toEqual([]);
    expect([...withOpen(none, "b", false)]).toEqual(["b"]);
  });

  it("says what a group may do from its bindings", () => {
    const crb = (role: string) => ({ kind: "ClusterRoleBinding" as const, name: "n", role, namespace: "", managed: true });
    const rb = (role: string, namespace: string) => ({ kind: "RoleBinding" as const, name: "n", role, namespace, managed: true });
    expect(bindingSummary([crb("edit")])).toBe("edit · cluster");
    expect(bindingSummary([crb("cluster-admin")])).toBe("cluster-admin");
    expect(bindingSummary([rb("edit", "team-b"), rb("edit", "team-a")])).toBe("edit · ns team-a,team-b");
    expect(bindingSummary([crb("view"), rb("edit", "team-a")])).toBe("view · cluster; edit · ns team-a");
    expect(bindingSummary([])).toBe("");
    expect(groupAccess({ bindings: [], rbacError: undefined })).toBe("⚠ no RBAC binding");
    expect(groupAccess({ bindings: [], rbacError: "forbidden" })).toBe("RBAC unknown: forbidden");
    expect(groupStatus({ bindings: [crb("view")] })).toBe("Bound");
    expect(accessClass("⚠ no RBAC binding")).toBe("oc-warn");
    expect(accessClass("RBAC unknown: x")).toBe("grp-dim");
    expect(accessClass("edit · cluster")).toBeUndefined();
  });

  it("counts the bindings of the groups k9w impersonates, not only the group's own name", () => {
    // k9w:super-admin without a row of its own is impersonated as k9w:admin: its binding is the group's.
    const g = {
      bindings: [{ kind: "ClusterRoleBinding" as const, name: "k9w-admin", role: "cluster-admin", namespace: "", managed: false, subject: "k9w:admin" }],
      impersonates: ["k9w:admin"],
    };
    expect(groupAccess(g)).toBe("cluster-admin");
    expect(groupStatus(g)).toBe("Bound");
    const unbound = { bindings: [], impersonates: ["k9w:ns:qa:viewer"] };
    expect(groupAccess(unbound)).toBe("⚠ no RBAC binding");
  });

  it("checks group and namespace names like the server", () => {
    expect(groupNameProblem("")).toBe("");
    for (const ok of ["team-a:dev", "a", "k9w:viewer", "e2e:team", "a.b_c-d"]) expect(groupNameProblem(ok), ok).toBe("");
    expect(groupNameProblem("Team")).toMatch(/only a-z/);
    expect(groupNameProblem("team a")).toMatch(/only a-z/);
    expect(groupNameProblem(":team")).toMatch(/start and end/);
    expect(groupNameProblem("team:")).toMatch(/start and end/);
    expect(groupNameProblem("a".repeat(65))).toMatch(/64/);
    expect(groupNameProblem("a".repeat(64))).toBe("");
    expect(namespaceProblem("team-a")).toBe("");
    expect(namespaceProblem("Team")).not.toBe("");
    expect(namespaceProblem("-a")).not.toBe("");
    expect(parseNamespaces("team-a, team-b  team-a,")).toEqual(["team-a", "team-b"]);
    expect(parseNamespaces(" ")).toEqual([]);
  });

  it("previews the RBAC objects a new group gets", () => {
    expect(rbacPreview("team-a:dev", "edit", [])).toEqual(["ClusterRoleBinding k9w-group-team-a-dev → ClusterRole edit"]);
    expect(rbacPreview("t", "view", ["a", "b"])).toEqual(["RoleBinding k9w-group-t in a → ClusterRole view", "RoleBinding k9w-group-t in b → ClusterRole view"]);
  });

  it("offers the users that are not in the group, never the own account", () => {
    const us = [u({ username: "a" }), u({ username: "b" }), u({ username: "me", self: true })];
    expect(addableUsers(us, { members: ["a"] }).map((x) => x.username)).toEqual(["b"]);
  });
});

describe("the groups tree glyphs", () => {
  const parent: Record<string, string | undefined> = { "g:a": undefined, "u:a/x": "g:a", "u:a/y": "g:a", "u:a/z": "g:a", "g:b": undefined, "u:b/x": "g:b", "g:c": undefined };
  const p = (k: string) => parent[k];
  it("draws └─ on the last member of each group as shown, ├─ on the others", () => {
    expect([...lastMembers(["g:a", "u:a/x", "u:a/y", "u:a/z", "g:b", "u:b/x", "g:c"], p)]).toEqual(["u:a/z", "u:b/x"]);
  });
  it("follows the order and the filter of the table", () => {
    expect([...lastMembers(["g:a", "u:a/z", "u:a/x"], p)]).toEqual(["u:a/x"]);
    expect([...lastMembers(["u:a/y", "u:b/x"], p)]).toEqual(["u:a/y", "u:b/x"]);
    expect(lastMembers([], p).size).toBe(0);
  });
});

describe("the edit modal's keys", () => {
  const ev = (key: string, o: Partial<KeyboardEvent> = {}) => ({ key, ctrlKey: false, metaKey: false, altKey: false, ...o });
  it("presses an action by its key, ctrl-d for ^d", () => {
    expect(keyMatches("x", ev("x"))).toBe(true);
    expect(keyMatches("x", ev("x", { ctrlKey: true }))).toBe(false);
    expect(keyMatches("^d", ev("d", { ctrlKey: true }))).toBe(true);
    expect(keyMatches("^d", ev("d"))).toBe(false);
    expect(keyMatches("D", ev("d"))).toBe(false);
    expect(keyMatches("-", ev("-"))).toBe(true);
    expect(keyMatches(undefined, ev("x"))).toBe(false);
    expect(keyMatches("x", ev("x", { altKey: true }))).toBe(false);
  });
});

describe("the edit modal's menu", () => {
  const it0 = (label: string, o: object = {}) => ({ label, onClick: () => {}, ...o });
  it("lists the dangerous actions last and leaves hidden ones out", () => {
    const rows = menuOrder([it0("delete", { danger: true, key: "^d" }), it0("edit", { key: "e" }), it0("gone", { hidden: true }), it0("test", { key: "t" })]);
    expect(rows.map((r) => r.label)).toEqual(["edit", "test", "delete"]);
  });
  it("wraps the cursor and draws keys and labels as a k9s menu", () => {
    expect(stepCursor(0, -1, 4)).toBe(3);
    expect(stepCursor(3, 1, 4)).toBe(0);
    expect(stepCursor(0, 1, 0)).toBe(0);
    expect(keyText("^d")).toBe("ctrl-d");
    expect(rowLabel("edit connection")).toBe("Edit connection");
  });
});

describe("the column glossaries", () => {
  const named = (cols: readonly GColumn[]) => cols.flatMap((c) => c.name.split(", "));
  it("explains every column of the Clusters table and of the Users table", () => {
    for (const c of CLUSTER_COLS) expect(named(CLUSTER_COLUMNS), c.name).toContain(c.name);
    for (const c of [...USERS_COLS, ...TREE_COLS]) expect(named(USER_COLUMNS), c.name).toContain(c.name);
  });
  it("keeps each column to one short line, values as chips", () => {
    for (const c of [...CLUSTER_COLUMNS, ...USER_COLUMNS]) {
      expect(c.line.split(/\s+/).length, c.name).toBeLessThanOrEqual(12);
      for (const g of c.values ?? []) for (const x of g.values) expect(x.v, c.name).not.toMatch(/^[,\s]/);
    }
  });
  it("opens on the page of a column, else the overview", () => {
    expect(CLUSTER_PAGES[pageOfColumn(CLUSTER_PAGES, "RBAC")]?.title).toBe("Access");
    expect(CLUSTER_PAGES[pageOfColumn(CLUSTER_PAGES, "mem")]?.title).toBe("Capacity");
    expect(CLUSTER_PAGES[pageOfColumn(CLUSTER_PAGES, "LAST ERROR")]?.title).toBe("Connection");
    expect(pageOfColumn(CLUSTER_PAGES, "")).toBe(-1);
    expect(pageOfColumn(CLUSTER_PAGES, "NOPE")).toBe(-1);
  });
  it("filters on the name, the line and the values", () => {
    const rbac = CLUSTER_COLUMNS.find((c) => c.name === "RBAC")!;
    expect(columnMatches(rbac, "out of date")).toBe(true);
    expect(columnMatches(rbac, "kubectl")).toBe(true);
    expect(columnMatches(rbac, "latency")).toBe(false);
  });
});

describe("chartGroups (k9w in a cluster: the tree from the chart's groups)", () => {
  it("lists each allowed group with its accounts, read-only", async () => {
    const { chartGroups, buildTree, groupAccess, groupStatus, CHART_ACCESS } = await import("../groups");
    const u = (username: string, groups: string[]) => ({ username, groups, totp: true, recoveryCodes: 10 }) as any;
    const users = [u("admin", ["k9w:super-admin"]), u("quanvnh", ["k9w:editor", "k9w:viewer"])];
    const gs = chartGroups(users, ["k9w:viewer", "k9w:editor", "k9w:super-admin"]);
    expect(gs.map((g) => [g.name, g.members])).toEqual([
      ["k9w:viewer", ["quanvnh"]],
      ["k9w:editor", ["quanvnh"]],
      ["k9w:super-admin", ["admin"]],
    ]);
    expect(gs.every((g) => g.chart && g.builtin)).toBe(true);
    expect(groupAccess(gs[0]!)).toBe(CHART_ACCESS);
    expect(groupStatus(gs[0]!)).toBe("Chart");
    const t = buildTree(users, gs, new Set());
    expect(t.filter((r) => r.kind === "user").map((r) => `${r.group.name}/${(r as any).user.username}`)).toEqual(["k9w:viewer/quanvnh", "k9w:editor/quanvnh", "k9w:super-admin/admin"]);
  });
});

describe("oneRole", () => {
  it("keeps only the highest built-in group, and every custom group", () => {
    expect(oneRole(["k9w:viewer", "k9w:editor"])).toEqual(["k9w:editor"]);
    expect(oneRole(["k9w:viewer", "k9w:super-admin", "team-a"])).toEqual(["k9w:super-admin", "team-a"]);
    expect(oneRole(["team-a"])).toEqual(["team-a"]);
    expect(oneRole([])).toEqual([]);
  });
});
