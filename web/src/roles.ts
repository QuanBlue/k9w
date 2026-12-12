// What each k9w group and each access-table role can do: the one source for the role info dialog and for the
// tables in docs/security.md (roles.test.ts keeps them, and the k9w-edit rules of internal/clusters/rbac.go,
// in step). The server enforces; this only describes. A change of a rule there is a change here.

export const BUILTIN_GROUPS = ["k9w:viewer", "k9w:editor", "k9w:super-admin"] as const;
export type BuiltinGroup = (typeof BUILTIN_GROUPS)[number];

export const isBuiltinGroup = (g: string): g is BuiltinGroup => (BUILTIN_GROUPS as readonly string[]).includes(g);

/** The columns of the comparison: the built-in groups and the k9w cluster admin (an access-table role, not a group). */
export const COLUMNS = ["k9w:super-admin", "k9w cluster admin", "k9w:editor", "k9w:viewer"] as const;

/** One row of the comparison: who may do it, in COLUMNS order. */
export interface Capability {
  label: string;
  who: readonly [boolean, boolean, boolean, boolean];
}

const BOTH = [true, true, false, false] as const;
const ADMIN = [true, false, false, false] as const;

export const CAPABILITIES: readonly Capability[] = [
  { label: "Open the admin console", who: BOTH },
  { label: "Create accounts and give them viewer or editor in listed namespaces of a cluster it administers", who: BOTH },
  { label: "Reset, lock, sign out or delete an account whose every right is on clusters it administers", who: BOTH },
  { label: "Change any account, its groups, or an administrator's account", who: ADMIN },
  { label: "Give admin, custom, cluster-admin, all-namespace or group rows; any row on kube-system or a protected namespace", who: ADMIN },
  { label: "Create or delete a group; change the group allowlist", who: ADMIN },
  { label: "Add or delete a cluster; change its kubeconfig, server or credentials", who: ADMIN },
  { label: "Test clusters; change their name, label and colour", who: BOTH },
  { label: "Security and server settings, the primary kubeconfig and context", who: ADMIN },
  { label: "AI settings, usage limits and stored conversations", who: ADMIN },
  { label: "Audit log and statistics", who: BOTH },
  { label: "Backup: status, run, export, check or restore", who: ADMIN },
  { label: "Act in protected namespaces and kube-system (the cluster's RBAC still applies)", who: ADMIN },
  { label: "Use the assistant (default allowed groups)", who: [true, false, true, false] },
];

export interface GroupInfo {
  summary: string;
  inK9w: string;
  onClusters: string;
  /** What it is refused. */
  cannot: readonly string[];
  giveTo: string;
}

const NO_CONSOLE = "Use the admin console, or manage accounts, clusters, settings or backups";

export const GROUP_INFO: Record<BuiltinGroup, GroupInfo> = {
  "k9w:viewer": {
    summary: "A read-only user.",
    inK9w: "The cluster views. No admin console; the assistant only if AI settings allow the group.",
    onClusters: "What each table gives the group or the account (usually viewer). A group with no row reaches nothing.",
    cannot: [NO_CONSOLE, "Change anything in a cluster where the table gives viewer", "Read Secrets"],
    giveTo: "Anyone who only needs to look.",
  },
  "k9w:editor": {
    summary: "A user who changes workloads where the access tables allow it.",
    inK9w: "The cluster views and, by default, the assistant. No admin console.",
    onClusters: "What each table gives the group or the account (usually editor in some namespaces). A group with no row reaches nothing.",
    cannot: [NO_CONSOLE, "Read Secrets through the editor role", "Change RBAC or impersonate"],
    giveTo: "Developers and operators who deploy and debug.",
  },
  "k9w:super-admin": {
    summary: "Full administrator of k9w (k9w:admin before), and the only one who gives wide cluster rights.",
    inK9w: "Every section of the admin console, including accounts of every kind, cluster connections, settings, AI and backups.",
    onClusters: "admin on all namespaces of every cluster, unless a table has its own k9w:super-admin row that lowers it.",
    cannot: ["Change their own account in Admin > Users", "Go past the cluster's RBAC: k9w impersonates, Kubernetes decides"],
    giveTo: "The few people who own k9w and its clusters.",
  },
};

/** The k9w cluster admin: a row of one cluster's access table, not a group. */
export const CLUSTER_ADMIN_INFO: GroupInfo = {
  summary: "The k9w cluster admin of one cluster: the role \"cluster-admin\" of its access table (a user or group row). Not the Kubernetes ClusterRole cluster-admin.",
  inK9w: "The admin console's Users, Audit log, Clusters and Statistics, for the clusters it administers: their accounts, events and statistics, and their name, label and colour.",
  onClusters:
    "ClusterRole admin on every namespace of that cluster but kube-system and the protected namespaces (k9w refuses those), and reads of nodes, namespaces and volumes. No RBAC, CRD, webhook or other cluster-scoped writes.",
  cannot: [
    "Give admin, custom or cluster-admin, a role on all namespaces, kube-system or a protected namespace, or a group row",
    "Change an account with rights elsewhere, an administrator, or anyone's groups",
    "Add or delete a cluster, or change its credentials",
    "Settings, AI, backups, groups and the allowlist",
  ],
  giveTo: "Whoever runs one cluster for a team: onboards its people with viewer or editor in its namespaces.",
};

export const CUSTOM_GROUP_INFO: GroupInfo = {
  summary: "A group of your own. Its rights are the Kubernetes bindings made for it.",
  inK9w: "No admin console. Only k9w:super-admin can create or delete it.",
  onClusters: "A custom row impersonates the group itself: the cluster's RoleBindings and ClusterRoleBindings for it decide.",
  cannot: [NO_CONSOLE],
  giveTo: "A team with its own Kubernetes role, for example view or edit in its namespaces.",
};

export const groupInfo = (g: string): GroupInfo => (isBuiltinGroup(g) ? GROUP_INFO[g] : CUSTOM_GROUP_INFO);

/** What every account must do, whatever its group. */
export const SIGN_IN_RULE = "Every account needs a second factor (authenticator app or passkey). Each change in the admin console also asks for a verification from the last 5 minutes.";

/** The resources of the ClusterRole k9w-edit, as internal/clusters/rbac.go lists them. */
export const EDIT_RESOURCES = [
  "pods", "pods/attach", "pods/exec", "pods/portforward", "pods/proxy",
  "configmaps", "endpoints", "persistentvolumeclaims", "persistentvolumeclaims/status", "replicationcontrollers", "replicationcontrollers/scale", "serviceaccounts", "services", "services/proxy",
  "daemonsets", "deployments", "deployments/rollback", "deployments/scale", "replicasets", "replicasets/scale", "statefulsets", "statefulsets/scale",
  "horizontalpodautoscalers", "cronjobs", "jobs", "ingresses", "networkpolicies", "poddisruptionbudgets", "leases",
] as const;

export const EDIT_VERBS = ["create", "delete", "deletecollection", "patch", "update"] as const;

export interface RoleInfo {
  role: "none" | "viewer" | "editor" | "admin" | "custom" | "cluster-admin";
  /** The Kubernetes roles the generated manifest binds. */
  binds: string;
  can: string;
  /** Who may give it in an access table. */
  givenBy: string;
}

const ANY = "k9w:super-admin; a k9w cluster admin to a user, in listed namespaces";
const SUPER = "k9w:super-admin";

export const ACCESS_ROLES: readonly RoleInfo[] = [
  { role: "none", binds: "nothing", can: "Names the account but gives no access.", givenBy: ANY },
  { role: "viewer", binds: "ClusterRole view", can: "get, list and watch most objects. No Secrets, no changes.", givenBy: ANY },
  {
    role: "editor",
    binds: "ClusterRoles view and k9w-edit",
    can: `view, plus ${EDIT_VERBS.join(", ")} on workloads, pods (logs, exec, port forward, debug via pods/ephemeralcontainers), services, config maps, volume claims and the like. No Secrets, RBAC or impersonation.`,
    givenBy: ANY,
  },
  { role: "admin", binds: "all namespaces: cluster-admin; namespaces: ClusterRole admin", can: "All namespaces: everything. A namespace: everything in it, Secrets and roles included.", givenBy: SUPER },
  { role: "custom", binds: "the group's own bindings", can: "Whatever the cluster's bindings for that group allow; k9w does not know.", givenBy: SUPER },
  {
    role: "cluster-admin",
    binds: "ClusterRoles admin and k9w-cluster-read (group k9w:cluster-admin)",
    can: "The k9w cluster admin (not the Kubernetes ClusterRole cluster-admin): everything in every namespace but kube-system and the protected ones, which k9w refuses; reads nodes, namespaces and volumes; no cluster-scoped writes. In k9w: this cluster's accounts and viewer or editor rows.",
    givenBy: SUPER,
  },
];

export const SCOPE_RULE = "A row covers all namespaces or the namespaces listed. Cluster-scoped objects (nodes, namespaces, CRDs) need an all-namespaces row. A Helm install binds the built-in groups with the chart's own values.";

/** The STATUS and ACCESS texts of the Users view that need an explanation, and what to do. */
export const WARNINGS: readonly { text: string; means: string; fix: string }[] = [
  { text: "Bound", means: "On the primary cluster a binding names a group k9w impersonates for this group: the role group of its access-table row (k9w:admin for k9w:super-admin without a row of its own), or the group itself for a custom row.", fix: "Nothing to fix." },
  { text: "No binding", means: "Also shown as \"no RBAC binding\": nothing on the primary cluster binds the groups k9w impersonates for this group, or its access table gives it nothing.", fix: "In Clusters press y and apply the RBAC manifest; for a group of your own, create a RoleBinding or ClusterRoleBinding." },
  { text: "RBAC error", means: "The bindings could not be read.", fix: "Check that k9w may list RoleBindings and ClusterRoleBindings." },
  { text: "no cluster", means: "No access table names the account or group.", fix: "In Clusters press x and add a row with a role and namespaces." },
  { text: "Pending 2FA", means: "The account has no second factor yet.", fix: "The user signs in and sets one up." },
  { text: "Link pending", means: "The enrollment link was not used yet.", fix: "Nothing, or press p for a new link if it was lost." },
  { text: "Link expired", means: "The enrollment link ran out.", fix: "Press p for a new link." },
];

const mark = (b: boolean) => (b ? "✓" : "×");

/** The comparison table of docs/security.md. */
export function capabilitiesMarkdown(): string {
  return [
    `| Capability | ${COLUMNS.map((g) => (g.startsWith("k9w:") ? `\`${g}\`` : g)).join(" | ")} |`,
    `|---|${COLUMNS.map(() => "---|").join("")}`,
    ...CAPABILITIES.map((c) => `| ${c.label} | ${c.who.map(mark).join(" | ")} |`),
  ].join("\n");
}

/** The access-role table of docs/security.md. */
export function accessRolesMarkdown(): string {
  return ["| Role | Binds | What it can do | Given by |", "|---|---|---|---|", ...ACCESS_ROLES.map((r) => `| \`${r.role}\` | ${r.binds} | ${r.can} | ${r.givenBy} |`)].join("\n");
}
