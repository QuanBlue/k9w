// The access table of a cluster, without a DOM: who may use a cluster, with which role and in
// which namespaces. The server decides (it impersonates the groups the table gives and the
// cluster's RBAC enforces them); the checks here only keep a form from sending what the server
// would refuse, and the "reach" of an account is the same computation as internal/clusters
// Compute, for the read-only view in Admin > Users.

import type { AccessEntry, AccessRole, AdminCluster, Me, MeAccess } from "./api";

export const ADMIN_GROUP = "k9w:admin";
export const NS_GROUP_PREFIX = "k9w:ns:";
export const MAX_ENTRIES = 200;
export const MAX_NAMESPACES = 50;

export const ROLES: readonly AccessRole[] = ["viewer", "editor", "admin"];

export const ROLE_NOTE: Record<AccessRole | "custom", string> = {
  viewer: "read most objects, not Secrets",
  editor: "read, and change workloads and config (not Secrets)",
  admin: "everything in the namespaces (cluster-admin on all of them)",
  custom: "the group's own RBAC bindings on the cluster decide",
};

const NS_RE = /^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$/;

/** Why a namespace name is not accepted, or "" (a DNS-1123 label). */
export function nsProblem(v: string): string {
  if (v === "") return "";
  if (v.length > 63) return "at most 63 characters";
  if (!NS_RE.test(v)) return "lowercase letters, digits and '-'; start and end with a letter or digit";
  return "";
}

/** Why a subject name is not accepted, or "". */
export function nameProblem(subject: AccessEntry["subject"], v: string): string {
  if (v === "") return "";
  if (v.length > 128) return "at most 128 characters";
  if (/[\s\u0000-\u001f\u007f,]/.test(v)) return "no spaces, commas or control characters";
  if (subject === "user" && v.includes(":")) return "a user name has no ':'";
  if (subject === "group") {
    if (v.toLowerCase().startsWith("system:")) return "system: groups are reserved";
    if (v.startsWith(NS_GROUP_PREFIX)) return `${NS_GROUP_PREFIX} is reserved`;
    if (v === ADMIN_GROUP) return `${ADMIN_GROUP} is always cluster admin; it is the fixed row`;
  }
  return "";
}

/** The first problem of a table, in words, or "". Empty names are a problem too. */
export function tableProblem(rows: readonly AccessEntry[]): string {
  if (rows.length > MAX_ENTRIES) return `at most ${MAX_ENTRIES} entries`;
  const seen = new Set<string>();
  for (const [i, r] of rows.entries()) {
    const at = `row ${i + 1}`;
    if (r.name.trim() === "") return `${at}: a name is required`;
    const p = nameProblem(r.subject, r.name.trim());
    if (p) return `${at}: ${p}`;
    if (r.namespaces.length > MAX_NAMESPACES) return `${at}: at most ${MAX_NAMESPACES} namespaces`;
    for (const ns of r.namespaces) {
      const q = nsProblem(ns);
      if (q) return `${at}: namespace "${ns}": ${q}`;
    }
    if (r.role === "custom" && (r.subject !== "group" || r.namespaces.length > 0)) return `${at}: the custom role is for a group on all namespaces`;
    const key = JSON.stringify([r.subject, r.name.trim(), r.role, [...r.namespaces].sort()]);
    if (seen.has(key)) return `${at}: the same entry twice`;
    seen.add(key);
  }
  return "";
}

/** The rows as the API wants them: trimmed, namespaces sorted and unique. */
export function cleanTable(rows: readonly AccessEntry[]): AccessEntry[] {
  return rows.map((r) => ({ subject: r.subject, name: r.name.trim(), role: r.role, namespaces: [...new Set(r.namespaces.map((n) => n.trim()).filter((n) => n !== ""))].sort() }));
}

/** "all" or "team-a, team-b". */
export const nsText = (ns: readonly string[]): string => (ns.length === 0 ? "all" : ns.join(", "));

/** The ACCESS cell of the clusters table: "3 entries", "admins only". */
export function accessCell(c: Pick<AdminCluster, "access">): string {
  const n = c.access?.length ?? 0;
  if (n === 0) return "admins only";
  const scoped = c.access!.filter((e) => e.namespaces.length > 0).length;
  return `${n} ${n === 1 ? "entry" : "entries"}${scoped > 0 ? ` (${scoped} in namespaces)` : ""}`;
}

/** The RBAC cell: "ok", or "out of date" when the manifest changed since it was applied. */
export const rbacCell = (c: Pick<AdminCluster, "rbacStale">): string => (c.rbacStale ? "out of date" : "ok");

// ---- what an account reaches ----

export interface Reach {
  /** Highest role anywhere on the cluster. */
  role: AccessRole | "custom";
  /** A role covers every namespace. */
  all: boolean;
  /** Namespace -> highest namespace-scoped role. */
  ns: Record<string, AccessRole>;
}

const RANK: Record<string, number> = { admin: 4, editor: 3, viewer: 2, custom: 1 };

/**
 * What an account (a user name and its groups) may do on one cluster, from its table: the union of
 * the entries that name the user or one of the groups. k9w:admin is admin everywhere. undefined: no access.
 */
export function reachOf(table: readonly AccessEntry[] | undefined, user: string, groups: readonly string[]): Reach | undefined {
  if (groups.includes(ADMIN_GROUP)) return { role: "admin", all: true, ns: {} };
  let out: Reach | undefined;
  for (const e of table ?? []) {
    const match = (e.subject === "user" && e.name === user) || (e.subject === "group" && groups.includes(e.name));
    if (!match) continue;
    out ??= { role: e.role, all: false, ns: {} };
    if ((RANK[e.role] ?? 0) > (RANK[out.role] ?? 0)) out.role = e.role;
    if (e.namespaces.length === 0) out.all = true;
    else for (const n of e.namespaces) if ((RANK[e.role] ?? 0) > (RANK[out.ns[n] ?? ""] ?? 0)) out.ns[n] = e.role as AccessRole;
  }
  return out;
}

/** "editor", "viewer in team-a, team-b; editor in team-c", "editor (all), admin in team-a". */
export function reachText(r: Reach): string {
  const byRole = new Map<string, string[]>();
  for (const [n, role] of Object.entries(r.ns)) byRole.set(role, [...(byRole.get(role) ?? []), n]);
  const parts = [...byRole.entries()].sort((a, b) => (RANK[b[0]] ?? 0) - (RANK[a[0]] ?? 0)).map(([role, ns]) => `${role} in ${ns.sort().join(", ")}`);
  if (r.all) parts.unshift(parts.length > 0 ? `${r.role} (all namespaces)` : r.role);
  return parts.join("; ");
}

/** The clusters an account reaches, "default: editor; prod: viewer in team-a", or "no cluster". */
export function reachSummary(clusters: readonly AdminCluster[], user: string, groups: readonly string[]): string {
  const parts: string[] = [];
  for (const c of clusters) {
    const r = reachOf(c.access, user, groups);
    if (r) parts.push(`${c.id}: ${reachText(r)}`);
  }
  return parts.length > 0 ? parts.join("   ") : "no cluster";
}

/** The clusters a group (as such) is named in. */
export function groupReachSummary(clusters: readonly AdminCluster[], group: string): string {
  const parts: string[] = [];
  for (const c of clusters) {
    const rows = (c.access ?? []).filter((e) => e.subject === "group" && e.name === group);
    if (rows.length === 0) continue;
    const r = reachOf(rows, "", [group]);
    if (r) parts.push(`${c.id}: ${reachText(r)}`);
  }
  return parts.length > 0 ? parts.join("   ") : "no cluster";
}

// ---- the signed-in user ----

/** The namespaces a user whose roles are all namespace-scoped is limited to; null when every namespace is allowed. */
export function restrictedNamespaces(a: MeAccess | undefined): string[] | null {
  return a && !a.all && a.namespaces.length > 0 ? a.namespaces : null;
}

/** The header's text for a user limited to namespaces: "editor in k9w-e2e", "viewer in a, b; editor in c"; "" for everyone else. */
export function roleLabel(me: Pick<Me, "access"> | null | undefined): string {
  const a = me?.access;
  if (!a || (a.all && a.namespaces.length === 0)) return "";
  const r: Reach = { role: a.role as AccessRole, all: a.all, ns: a.nsRoles ?? Object.fromEntries(a.namespaces.map((n) => [n, a.role as AccessRole])) };
  return reachText(r);
}
