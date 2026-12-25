// The access table of a cluster, without a DOM: who may use a cluster, with which role and in
// which namespaces. The server decides (it impersonates the groups the table gives and the
// cluster's RBAC enforces them); the checks here only keep a form from sending what the server
// would refuse, and the "reach" of an account is the same computation as internal/clusters
// Compute, for the read-only view in Admin > Users.
//
// k9w:super-admin has a row like any group (assess-1 D4): a table without one gives it admin on all
// namespaces (the implicit row the server shows), and a super-admin may lower it per cluster. A
// row with "none" (assess-1 D3) gives nothing until namespaces are assigned. The role
// "cluster-admin" makes a user or group the k9w cluster admin of the cluster: it manages that
// cluster's accounts and the viewer and editor rows it may give (Delegable). It is not the
// Kubernetes ClusterRole cluster-admin: on the cluster it is the ClusterRole admin, with
// kube-system and the protected namespaces kept out by k9w.

import type { AccessEntry, AccessRole, AdminCluster, Ceiling, Me, MeAccess } from "./api";
import type { OptIn } from "./listbox";

export const ADMIN_GROUP = "k9w:super-admin";
/** The group k9w impersonates for a cluster-admin row: never a row's subject. */
export const CLUSTER_ADMIN_GROUP = "k9w:cluster-admin";
/** Group names of older releases, refused in a row. */
export const LEGACY_GROUPS = ["k9w:admin", "k9w:app-admin"];
/** A k9w cluster admin never gives a role here, whatever is protected. */
export const SCOPED_OUT_NAMESPACE = "kube-system";
export const NS_GROUP_PREFIX = "k9w:ns:";
export const MAX_ENTRIES = 200;
export const MAX_NAMESPACES = 50;

export const ROLES: readonly AccessRole[] = ["viewer", "editor", "admin"];

/** The roles of a row; "cluster-admin" only for a super-admin to give. */
export const ALL_ROLES: readonly (AccessRole | "cluster-admin")[] = ["viewer", "editor", "admin", "cluster-admin"];

/** How the dialogs name a role: "cluster-admin" is the k9w cluster admin, not the Kubernetes ClusterRole. */
export const roleName = (r: AccessEntry["role"]): string => (r === "cluster-admin" ? "k9w cluster admin" : r);

export const ROLE_NOTE: Record<AccessEntry["role"], string> = {
  viewer: "read most objects, not Secrets",
  editor: "read, and change workloads and config (not Secrets)",
  admin: "everything in the namespaces (cluster-admin on all of them)",
  custom: "the group's own RBAC bindings on the cluster decide",
  "cluster-admin":
    "k9w cluster admin: manages this cluster's accounts and gives viewer or editor in listed namespaces; ClusterRole admin on the cluster without kube-system and protected namespaces. Not the Kubernetes ClusterRole cluster-admin.",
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
    if (v.toLowerCase().startsWith("system:") || v.toLowerCase().startsWith("kubeadm:")) return "system: and kubeadm: groups are reserved";
    if (v.startsWith(NS_GROUP_PREFIX)) return `${NS_GROUP_PREFIX} is reserved`;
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
    if (r.role === "custom" && (r.subject !== "group" || r.namespaces.length > 0 || r.none)) return `${at}: the custom role is for a group on all namespaces`;
    if (r.role === "cluster-admin" && (r.namespaces.length > 0 || r.none)) return `${at}: a k9w cluster admin is on all namespaces`;
    if (r.subject === "group" && (r.name.trim() === CLUSTER_ADMIN_GROUP || LEGACY_GROUPS.includes(r.name.trim())))
      return `${at}: ${r.name.trim()} is reserved${LEGACY_GROUPS.includes(r.name.trim()) ? " (a name of an older release: use k9w:super-admin, or a row with the cluster-admin role)" : ""}`;
    if (r.none && r.namespaces.length > 0) return `${at}: "none" and namespaces together`;
    const key = JSON.stringify([r.subject, r.name.trim(), r.role, [...r.namespaces].sort(), !!r.none]);
    if (seen.has(key)) return `${at}: the same entry twice`;
    seen.add(key);
  }
  return "";
}

/** The rows as the API wants them: trimmed, namespaces sorted and unique; "none" only on a row without namespaces. */
export function cleanTable(rows: readonly AccessEntry[]): AccessEntry[] {
  return rows.map((r) => {
    const namespaces = [...new Set(r.namespaces.map((n) => n.trim()).filter((n) => n !== ""))].sort();
    const e: AccessEntry = { subject: r.subject, name: r.name.trim(), role: r.role, namespaces };
    if (r.none && namespaces.length === 0 && r.role !== "custom" && r.role !== "cluster-admin") e.none = true;
    return e;
  });
}

/** "all", "none" or "team-a, team-b". */
export const nsText = (ns: readonly string[], none = false): string => (none ? "none" : ns.length === 0 ? "all" : ns.join(", "));

/** The k9w:super-admin row a table without one has: admin on all namespaces. */
export const adminRow = (): AccessEntry => ({ subject: "group", name: ADMIN_GROUP, role: "admin", namespaces: [] });

const isAdminRow = (e: AccessEntry) => e.subject === "group" && e.name === ADMIN_GROUP;

/** The table as the server applies it: with the implicit k9w:super-admin row when it names none. */
export function effective(table: readonly AccessEntry[] | undefined): AccessEntry[] {
  const t = [...(table ?? [])];
  return t.some(isAdminRow) ? t : [adminRow(), ...t];
}

/** A row that gives a role on every namespace, kube-system included, other than the default k9w:super-admin row. */
export const allNamespacesRow = (e: AccessEntry): boolean =>
  !e.none && e.namespaces.length === 0 && e.role !== "custom" && e.role !== "cluster-admin" && !(isAdminRow(e) && e.role === "admin");

/**
 * A row a k9w cluster admin may add, change or remove (the server's clusters.Delegable): a user row with
 * viewer or editor in listed namespaces, none of them kube-system (the server also refuses the protected
 * namespaces), or a user row that gives nothing yet ("none").
 */
export const delegable = (e: AccessEntry): boolean =>
  e.subject === "user" &&
  ((!!e.none && e.namespaces.length === 0) || ((e.role === "viewer" || e.role === "editor") && !e.none && e.namespaces.length > 0 && !e.namespaces.includes(SCOPED_OUT_NAMESPACE)));

/** A row only a super-admin may add, change or remove. */
export const grantsClusterAdmin = (e: AccessEntry): boolean => !delegable(e);

/** The rows of a table, the implicit k9w:super-admin row included, that only a super-admin may add, change or remove, as one comparable text. */
export const adminRows = (table: readonly AccessEntry[] | undefined): string =>
  [...new Set(effective(table).filter(grantsClusterAdmin).map((e) => JSON.stringify([e.subject, e.name, e.role, [...e.namespaces].sort(), !!e.none])))].sort().join();

/** Why a k9w cluster admin cannot make such a change. */
export const ADMIN_ROWS_ONLY =
  "A k9w cluster admin adds, changes or removes only user rows with viewer or editor in listed namespaces (never all namespaces, kube-system or a protected namespace); every other row is for members of k9w:super-admin.";

/** Why a k9w cluster admin cannot add a cluster or change what it connects with. */
export const CONNECTION_ADMIN_ONLY = "Only members of k9w:super-admin can add or delete a cluster or change its kubeconfig, server or credentials.";

/** The ACCESS cell of the clusters table: "3 entries", "admins only". */
export function accessCell(c: Pick<AdminCluster, "access" | "accessExceeds">): string {
  const rows = effective(c.access);
  const over = (c.accessExceeds ?? []).filter((x) => x !== "").length;
  if (over > 0) return `${accessCell({ access: c.access })}, ${over} above the kubeconfig`;
  if (rows.every((e) => isAdminRow(e) && e.role === "admin" && e.namespaces.length === 0 && !e.none)) return "admins only";
  const n = rows.length;
  const scoped = rows.filter((e) => e.namespaces.length > 0).length;
  const waiting = rows.filter((e) => e.none).length;
  const notes = [scoped > 0 ? `${scoped} in namespaces` : "", waiting > 0 ? `${waiting} without namespaces` : ""].filter((x) => x !== "");
  return `${n} ${n === 1 ? "entry" : "entries"}${notes.length > 0 ? ` (${notes.join(", ")})` : ""}`;
}

/** The RBAC cell: "ok", or "out of date" when the manifest changed since it was applied; "n/a" with a shared identity (nothing to apply). */
export const rbacCell = (c: Pick<AdminCluster, "rbacStale" | "mode">): string => (c.mode === "shared" ? "n/a" : c.rbacStale ? "out of date" : "ok");

// ---- what an account reaches ----

export interface Reach {
  /** Highest role anywhere on the cluster. */
  role: AccessEntry["role"];
  /** A role covers every namespace. */
  all: boolean;
  /** Namespace -> highest namespace-scoped role. */
  ns: Record<string, AccessRole>;
}

const RANK: Record<string, number> = { "cluster-admin": 5, admin: 4, editor: 3, viewer: 2, custom: 1 };

/**
 * What an account (a user name and its groups) may do on one cluster, from its table, with the
 * implicit k9w:super-admin row. When an entry names the user, those of its groups do not count, but for
 * k9w:super-admin and cluster-admin (the server's rowsFor); otherwise the entries of the groups add up.
 * A row without namespaces ("none") gives nothing. undefined: no access.
 */
export function reachOf(table: readonly AccessEntry[] | undefined, user: string, groups: readonly string[]): Reach | undefined {
  let out: Reach | undefined;
  const rows = effective(table);
  const named = (e: AccessEntry) => user !== "" && e.subject === "user" && e.name === user;
  const own = rows.some(named);
  for (const e of rows) {
    if (e.none) continue;
    const viaGroup = e.subject === "group" && groups.includes(e.name) && (!own || isAdminRow(e) || e.role === "cluster-admin");
    if (!named(e) && !viaGroup) continue;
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
  if (r.all) parts.unshift(parts.length > 0 ? `${roleName(r.role)} (all namespaces)` : roleName(r.role));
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

/** Whether the account has cluster-wide admin or k9w cluster-admin access on the selected cluster. */
export function isClusterLevelAdmin(
  me: Partial<Pick<Me, "mode" | "access" | "superAdmin" | "groups" | "adminClusters" | "clusterId">> | null | undefined,
): boolean {
  if (!me) return false;
  if (me.access) {
    return me.access.role === "cluster-admin" || (me.access.role === "admin" && me.access.all);
  }
  if (me.mode !== "local") return true;
  if (me.superAdmin ?? me.groups?.includes(ADMIN_GROUP)) return true;
  return !!me.adminClusters?.includes(me.clusterId ?? "default");
}

/** Whether the account can administer clusterId in Admin > Clusters (super-admin or k9w cluster admin of that cluster). */
export function canAdministerCluster(
  me: Partial<Pick<Me, "mode" | "superAdmin" | "groups" | "adminClusters" | "clusterId">> | null | undefined,
  clusterId?: string,
): boolean {
  if (!me || me.mode !== "local") return false;
  if (me.superAdmin ?? me.groups?.includes(ADMIN_GROUP)) return true;
  const target = clusterId ?? me.clusterId ?? "default";
  return !!me.adminClusters?.includes(target);
}

/** Namespaces on a single namespace-scoped access row that are missing from Helm rbac.accessNamespaces. Empty when allowed is unknown. */
export function rowMissingAccessNamespaces(
  row: Pick<AccessEntry, "role" | "namespaces" | "none">,
  allowed: readonly string[] | undefined,
): string[] {
  if (allowed === undefined) return [];
  if (row.none || row.role === "custom" || row.role === "cluster-admin" || row.namespaces.length === 0) return [];
  const allowSet = new Set(allowed.map((n) => n.trim()).filter((n) => n !== ""));
  return [...new Set(row.namespaces.map((n) => n.trim()).filter((n) => n !== "" && !allowSet.has(n)))].sort();
}

/** All unique namespaces referenced by namespace-scoped rows that are missing from Helm rbac.accessNamespaces. Empty when allowed is unknown. */
export function missingAccessNamespaces(
  rows: readonly Pick<AccessEntry, "role" | "namespaces" | "none">[],
  allowed: readonly string[] | undefined,
): string[] {
  if (allowed === undefined) return [];
  const missing = new Set<string>();
  for (const r of rows) {
    for (const ns of rowMissingAccessNamespaces(r, allowed)) missing.add(ns);
  }
  return [...missing].sort();
}

/** Copyable Helm values YAML snippet listing the current rbac.accessNamespaces plus any missing namespaces. */
export function accessNamespacesSnippet(current: readonly string[], missing: readonly string[]): string {
  const merged: string[] = [];
  const seen = new Set<string>();
  for (const ns of current) {
    const t = ns.trim();
    if (t && !seen.has(t)) {
      seen.add(t);
      merged.push(t);
    }
  }
  const extra = [...new Set(missing.map((n) => n.trim()).filter((n) => n !== "" && !seen.has(n)))].sort();
  merged.push(...extra);
  return `rbac:\n  accessNamespaces: [${merged.join(", ")}]`;
}

/**
 * Namespace picker options for an access row:
 * - When `allowed` is undefined (remote cluster, shared-identity, or unknown list): offers all live namespaces not already on the row.
 * - When `allowed` is known (in-cluster primary): offers ONLY namespaces in `rbac.accessNamespaces` not already on the row;
 *   once live namespaces are loaded, any listed namespace that does not exist in the cluster is shown greyed out with "does not exist".
 */
export function namespacePickerOptions(
  existing: readonly string[],
  liveSpaces: readonly string[],
  liveLoaded: boolean,
  allowed: readonly string[] | undefined,
): OptIn[] {
  if (allowed === undefined) return liveSpaces.filter((n) => !existing.includes(n));
  const liveSet = new Set(liveSpaces);
  const seen = new Set<string>();
  const out: OptIn[] = [];
  for (const raw of allowed) {
    const ns = raw.trim();
    if (!ns || seen.has(ns) || existing.includes(ns)) continue;
    seen.add(ns);
    if (liveLoaded && !liveSet.has(ns)) {
      out.push({ value: ns, label: ns, disabled: true, note: "does not exist" });
    } else {
      out.push({ value: ns, label: ns });
    }
  }
  return out;
}

export type NamespacePickDecision =
  | { kind: "empty" }
  | { kind: "invalid"; message: string }
  | { kind: "not_in_helm"; namespace: string }
  | { kind: "does_not_exist"; namespace: string }
  | { kind: "ok"; namespace: string };

/** Evaluates whether a typed namespace can be added to an access row. */
export function namespacePickerDecision(
  input: string,
  allowed: readonly string[] | undefined,
  liveSpaces: readonly string[],
  liveLoaded: boolean,
): NamespacePickDecision {
  const v = input.trim();
  if (v === "") return { kind: "empty" };
  const p = nsProblem(v);
  if (p) return { kind: "invalid", message: `namespace "${v}": ${p}` };
  if (allowed !== undefined) {
    const allowSet = new Set(allowed.map((n) => n.trim()).filter(Boolean));
    if (!allowSet.has(v)) return { kind: "not_in_helm", namespace: v };
    if (liveLoaded && !liveSpaces.includes(v)) return { kind: "does_not_exist", namespace: v };
  }
  return { kind: "ok", namespace: v };
}

/**
 * Returns a valid typed namespace that is not in `allowed` and does not match any
 * remaining allowed namespace suggestion (so the Helm snippet note can appear live while typing).
 */
export function typedWantedNamespace(
  draft: string,
  allowed: readonly string[] | undefined,
  existing: readonly string[],
): string {
  if (allowed === undefined) return "";
  const v = draft.trim();
  if (v === "" || nsProblem(v) !== "") return "";
  const normAllowed = allowed.map((n) => n.trim()).filter(Boolean);
  if (normAllowed.includes(v)) return "";
  const lower = v.toLowerCase();
  if (normAllowed.some((ns) => !existing.includes(ns) && ns.toLowerCase().includes(lower))) return "";
  return v;
}

/**
 * Client-side check matching server `checkAccessNamespaces`: rejects new namespace-scoped rows
 * naming namespaces outside a known `rbac.accessNamespaces` list while allowing existing rows to stay.
 */
export function newAccessNamespaceProblem(
  prev: readonly AccessEntry[],
  next: readonly AccessEntry[],
  allowed: readonly string[] | undefined,
): string {
  if (allowed === undefined) return "";
  const allowSet = new Set(allowed.map((n) => n.trim()).filter(Boolean));
  for (const [i, e] of next.entries()) {
    if (e.none || e.namespaces.length === 0 || e.role === "custom" || e.role === "cluster-admin") continue;
    const bad = e.namespaces.filter(
      (ns) =>
        !allowSet.has(ns) &&
        !prev.some((o) => o.subject === e.subject && o.name === e.name && o.role === e.role && !o.none && o.namespaces.includes(ns)),
    );
    if (bad.length > 0) {
      return `row ${i + 1} (${e.name}): namespace(s) ${bad.join(", ")} not in Helm rbac.accessNamespaces; add them in Helm and run helm upgrade`;
    }
  }
  return "";
}

/** Whether the user can start pod debug sessions (ephemeral / copy pod) in ns ("" = any/all). */
export function canDebugPod(me: Pick<Me, "features" | "access"> | null | undefined, ns = ""): boolean {
  if (!me?.features.exec || !me.features.debug?.enabled) return false;
  const a = me.access;
  if (!a) return true;
  if (a.role === "viewer") return false;
  if (!a.all && ns !== "" && a.nsRoles?.[ns] === "viewer") return false;
  return true;
}

/** Whether the user can start node debug sessions on the selected cluster. */
export function canDebugNode(
  me: (Pick<Me, "features"> & Partial<Pick<Me, "mode" | "access" | "superAdmin" | "groups" | "adminClusters" | "clusterId">>) | null | undefined,
): boolean {
  if (!me?.features.exec || !me.features.debug?.enabled || !me.features.debug?.node) return false;
  return isClusterLevelAdmin(me);
}

// ---- shared identity: the ceiling ----

// A cluster whose kubeconfig may not impersonate runs with a shared identity: every user calls it as
// the kubeconfig, and k9w enforces the roles. The server refuses a new row above what the kubeconfig
// can back (its "ceiling", per namespace and on all namespaces) and marks the rows that exceed it
// (accessExceeds); the dialog greys out those roles with the same reason. The server decides; this
// only keeps the form from offering what it would refuse.

const WIDE_NEED: Record<string, number> = { viewer: 1, editor: 2, "cluster-admin": 4, admin: 5 };
const WIDE_HAS: Record<string, number> = { none: 0, viewer: 1, editor: 2, "cluster-admin": 4, admin: 5 };
const NS_NEED: Record<string, number> = { viewer: 1, editor: 2, admin: 3 };

const canOnly = (level: number): string =>
  level <= 0 ? "cannot read" : level === 1 ? "can only read" : level === 2 ? "can read and edit, not administer" : level < 5 ? "can administer namespaces, not everything" : "can do everything";

/** The ceiling in one namespace, as a rank (0 none, 1 viewer, 2 editor, 3 admin): its own, or that of all namespaces for one not read. */
export function nsCeiling(c: Ceiling, ns: string): number {
  const n = c.namespaces.find((x) => x.name === ns);
  if (n) return NS_NEED[n.max] ?? 0;
  return Math.min(WIDE_HAS[c.wide] ?? 0, 3);
}

/**
 * Why role on a row with these namespaces is above what the kubeconfig can back ("" when it is not):
 * "the kubeconfig can only read in team-a". A row with no namespace yet gives nothing and is never above;
 * custom always is (its rights are impersonated bindings). The server's clusters.rowExcess.
 */
export function ceilingProblem(c: Ceiling | undefined, role: AccessEntry["role"], namespaces: readonly string[], none = false): string {
  if (!c || none) return "";
  if (!c.known) return "the kubeconfig's rights are not known yet";
  if (role === "custom") return "the custom role needs impersonation; with a shared identity it gives nothing";
  if (namespaces.length === 0 || role === "cluster-admin") {
    const has = WIDE_HAS[c.wide] ?? 0;
    if (has >= (WIDE_NEED[role] ?? 99)) return "";
    return has === 0 ? "the kubeconfig has no right on all namespaces" : `the kubeconfig ${canOnly(has)} on the whole cluster`;
  }
  return namespaces
    .filter((ns) => nsCeiling(c, ns) < (NS_NEED[role] ?? 99))
    .map((ns) => `the kubeconfig ${canOnly(nsCeiling(c, ns))} in ${ns}`)
    .join("; ");
}
