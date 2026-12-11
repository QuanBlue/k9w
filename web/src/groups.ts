// Group management (admin console, Users section): the pure parts. A group's rights on a
// cluster come from that cluster's access table: k9w impersonates the role groups its rows map
// the group to (k9w:viewer, k9w:admin, k9w:ns:<ns>:<role>, ...; the group itself for a custom
// row), and the Kubernetes RBAC bindings of those groups decide. ACCESS shows them for the
// primary cluster. The Users section shows Group -> users as a tree.

import type { AdminGroup, AdminUser, GroupBinding } from "./api";
import { hasSecondFactor, userStatus } from "./views/userStatus";
import type { Col, Row } from "./ws/protocol";

// ---- names ----

const GROUP_RE = /^[a-z0-9]([a-z0-9:._-]{0,62}[a-z0-9])?$/;
const NS_RE = /^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$/;

/** Why a group name is not valid, or "" when it is (empty counts as fine: the form is just not filled yet). The same rule as the server. */
export function groupNameProblem(v: string): string {
  if (v === "") return "";
  if (v.length > 64) return "at most 64 characters";
  if (/[^a-z0-9:._-]/.test(v)) return "only a-z, 0-9, ':', '.', '_' and '-'";
  if (!GROUP_RE.test(v)) return "must start and end with a letter or digit";
  return "";
}

/** Why a namespace name is not valid, or "". */
export function namespaceProblem(v: string): string {
  if (v === "") return "";
  if (v.length > 63) return "at most 63 characters";
  if (!NS_RE.test(v)) return "lowercase letters, digits and '-'; start and end with a letter or digit";
  return "";
}

/** "team-a, team-b team-c" -> ["team-a", "team-b", "team-c"] (comma or space separated, no duplicates). */
export function parseNamespaces(text: string): string[] {
  return [...new Set(text.split(/[\s,]+/).filter((s) => s !== ""))];
}

export const ROLES = [
  { id: "view", note: "read-only: see most objects, not Secrets" },
  { id: "edit", note: "change workloads and config, not Secrets" },
  { id: "admin", note: "edit plus manage roles and bindings in a namespace" },
  { id: "cluster-admin", note: "everything, everywhere: dangerous", danger: true },
] as const;
export type GroupRole = (typeof ROLES)[number]["id"];

/** The object name k9w gives the RBAC binding of a group (':' and other invalid characters become '-'). */
export function rbacObjectName(group: string): string {
  return "k9w-group-" + group.replace(/[^a-z0-9.-]/g, "-");
}

/** What creating the group makes, one line each, for the dialog. */
export function rbacPreview(group: string, role: GroupRole, namespaces: readonly string[]): string[] {
  const name = rbacObjectName(group);
  if (namespaces.length === 0) return [`ClusterRoleBinding ${name} → ClusterRole ${role}`];
  return namespaces.map((ns) => `RoleBinding ${name} in ${ns} → ClusterRole ${role}`);
}

// ---- what a group may do ----

/** "edit · cluster", "edit · ns team-a,team-b", "cluster-admin"; several roles are joined with "; ". "" without bindings. */
export function bindingSummary(bindings: readonly GroupBinding[]): string {
  const byRole = new Map<string, { cluster: boolean; ns: string[] }>();
  for (const b of bindings) {
    const e = byRole.get(b.role) ?? { cluster: false, ns: [] };
    if (b.kind === "ClusterRoleBinding") e.cluster = true;
    else if (b.namespace && !e.ns.includes(b.namespace)) e.ns.push(b.namespace);
    byRole.set(b.role, e);
  }
  const parts: string[] = [];
  for (const [role, e] of byRole) {
    if (e.cluster) parts.push(role === "cluster-admin" ? role : `${role} · cluster`);
    if (e.ns.length > 0) parts.push(`${role} · ns ${e.ns.sort().join(",")}`);
  }
  return parts.join("; ");
}

/** Prefix of the ACCESS text when the bindings could not be read (shown dimmed). */
export const RBAC_UNKNOWN = "RBAC unknown";
/** Prefix of the ACCESS text for a group whose impersonated groups nothing in RBAC binds (shown as a warning). */
export const NO_BINDING = "⚠ no RBAC binding";

/** The ACCESS cell of a group row. */
/** What a group of the chart shows in place of its bindings (they are the chart's rbac.defaultBindings). */
export const CHART_ACCESS = "set by the chart (auth.groups, rbac.defaultBindings)";

export function groupAccess(g: Pick<AdminGroup, "bindings" | "rbacError" | "chart">): string {
  if (g.chart) return CHART_ACCESS;
  if (g.rbacError) return `${RBAC_UNKNOWN}: ${g.rbacError}`;
  if (g.bindings.length === 0) return NO_BINDING;
  return bindingSummary(g.bindings);
}

/** STATUS of a group row; the colour of the row follows it (Bound green, No binding amber, RBAC error red). */
export function groupStatus(g: Pick<AdminGroup, "bindings" | "rbacError" | "chart">): string {
  if (g.chart) return "Chart";
  if (g.rbacError) return "RBAC error";
  return g.bindings.length === 0 ? "No binding" : "Bound";
}

// ---- the tree ----

export const TREE_COLS: Col[] = ["NAME", "ACCESS", "2FA", "RECOVERY CODES", "STATUS"].map((name) => ({ name, priority: 0 }));

export const OPEN = "▾";
export const CLOSED = "▸";

export type TreeRow =
  | { kind: "group"; uid: string; group: AdminGroup; open: boolean; cells: unknown[] }
  | { kind: "user"; uid: string; group: AdminGroup; user: AdminUser; cells: unknown[] };

export const groupUid = (g: string) => `g:${g}`;
export const memberUid = (g: string, u: string) => `u:${g}/${u}`;

/** The NAME cell of a group row: `▾ k9w:editor (2)`, built-in ones marked. */
export function groupLabel(g: Pick<AdminGroup, "name" | "builtin" | "members">, open: boolean): string {
  return `${open ? OPEN : CLOSED} ${g.name} (${g.members.length})${g.builtin ? " [built-in]" : ""}`;
}

export function groupRank(g: Pick<AdminGroup, "name"> & Partial<Pick<AdminGroup, "bindings">>): number {
  switch (g.name) {
    case "k9w:viewer":
      return 10;
    case "k9w:editor":
      return 30;
    case "k9w:cluster-admin":
      return 80;
    case "k9w:admin":
      return 90;
    case "k9w:super-admin":
      return 100;
  }
  const bindings = g.bindings ?? [];
  if (bindings.some((b) => b.role === "cluster-admin")) return 50;
  if (bindings.some((b) => b.role === "admin")) return 40;
  if (bindings.some((b) => b.role === "edit")) return 35;
  return 20;
}

/** Sorts groups ascending from least privilege (top) to highest privilege (bottom), preserving relative order at equal rank. */
export function sortGroups<T extends Pick<AdminGroup, "name"> & Partial<Pick<AdminGroup, "bindings">>>(groups: readonly T[]): T[] {
  return [...groups].sort((a, b) => groupRank(a) - groupRank(b));
}

/** Sorts group names ascending from least privilege (top) to highest privilege (bottom), preserving relative order at equal rank. */
export function sortGroupNames(names: readonly string[]): string[] {
  return [...names].sort((a, b) => groupRank({ name: a }) - groupRank({ name: b }));
}

/**
 * The groups of a k9w in a cluster, where there is no groups API (the chart's auth.groups decide
 * them): each allowed group with the accounts in it, read-only, so the tree still shows who is where.
 */
export function chartGroups(users: readonly AdminUser[], names: readonly string[]): AdminGroup[] {
  return sortGroupNames(names).map((name) => ({ name, builtin: true, chart: true, bindings: [], members: users.filter((u) => u.groups.includes(name)).map((u) => u.username) }));
}

/** Group -> users, groups sorted ascending by privilege, members sorted by name; collapsed groups show no users. A user in several groups shows under each. */
export function buildTree(users: readonly AdminUser[], groups: readonly AdminGroup[], collapsed: ReadonlySet<string>): TreeRow[] {
  const byName = new Map(users.map((u) => [u.username, u]));
  const out: TreeRow[] = [];
  for (const g of sortGroups(groups)) {
    const open = !collapsed.has(g.name);
    out.push({ kind: "group", uid: groupUid(g.name), group: g, open, cells: [groupLabel(g, open), groupAccess(g), "", "", groupStatus(g)] });
    if (!open) continue;
    for (const name of [...g.members].sort()) {
      const u = byName.get(name);
      if (!u) continue;
      out.push({
        kind: "user",
        uid: memberUid(g.name, name),
        group: g,
        user: u,
        cells: [u.self ? `${u.username}(*)` : u.username, "", hasSecondFactor(u) ? "enrolled" : "not set up", u.recoveryCodes, userStatus(u)],
      });
    }
  }
  return out;
}

/**
 * Table rows of a tree. name is a sort key, so the table's default order is the tree order. A sort by a
 * column keeps the tree: a user row names its group row as parent, and the cells a sort compares are
 * the plain names (no fold mark, no member count).
 */
export function treeRows(tree: readonly TreeRow[]): Row[] {
  let gi = -1;
  let ui = 0;
  return tree.map((t) => {
    if (t.kind === "group") {
      gi++;
      ui = 0;
    } else ui++;
    const name = `${String(gi).padStart(4, "0")}.${String(ui).padStart(5, "0")}`;
    if (t.kind === "group") return { uid: t.uid, ns: "", name, cells: t.cells, sortText: { 0: t.group.name } };
    return { uid: t.uid, ns: "", name, cells: t.cells, parent: groupUid(t.group.name), sortText: { 0: t.user.username } };
  });
}

/**
 * The member rows drawn with `└─` (the last of their group as shown, after the filter and the sort);
 * the others get `├─`. keys is the shown order, parent gives a row's group row (undefined for a group).
 */
export function lastMembers(keys: readonly string[], parent: (key: string) => string | undefined): Set<string> {
  const out = new Set<string>();
  keys.forEach((k, i) => {
    const p = parent(k);
    if (p === undefined) return;
    const next = keys[i + 1];
    if (next === undefined || parent(next) !== p) out.add(k);
  });
  return out;
}

/** Expand/collapse state: the set of collapsed group names (default: all expanded). */
export function toggled(collapsed: ReadonlySet<string>, group: string): Set<string> {
  const s = new Set(collapsed);
  if (!s.delete(group)) s.add(group);
  return s;
}

export function withOpen(collapsed: ReadonlySet<string>, group: string, open: boolean): Set<string> {
  const s = new Set(collapsed);
  if (open) s.delete(group);
  else s.add(group);
  return s;
}

/** The ACCESS cell class: warning for a group without binding, dimmed when RBAC could not be read. */
export function accessClass(text: string): string | undefined {
  if (text === NO_BINDING) return "oc-warn";
  if (text.startsWith(RBAC_UNKNOWN)) return "grp-dim";
  return undefined;
}

/** Users that can still be added to a group (not members of it yet). */
export function addableUsers(users: readonly AdminUser[], group: Pick<AdminGroup, "members">): AdminUser[] {
  return users.filter((u) => !group.members.includes(u.username) && !u.self && !u.locked);
}
