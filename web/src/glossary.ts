// What the columns of the admin tables mean, in plain words: one source for the ⓘ dialogs of
// Admin > Clusters and Admin > Users and for the guide (guide/en.ts), so the two stay the same.
// `x` is a value as the table shows it.

import type { Row } from "./guide/content";

/** Admin > Clusters: each column and the values it can show. */
export const CLUSTER_COLUMNS: Row[] = [
  ["ID", "The short name of the cluster, used in its address `/c/<id>/` and in `:ctx <id>`. `(primary)` marks the cluster k9w runs with."],
  ["NAME", "The name shown in the header and the cluster picker."],
  ["MARK", "The label and colour an administrator gave the cluster (`m`), so a production cluster does not look like the lab. Shown in the header, the picker, `:about` and the overview. Empty when it has none."],
  ["SERVER", "The address of the cluster's API server."],
  ["AUTH", "How k9w signs in to the cluster: `kubeconfig`, `token` or `client cert`."],
  [
    "MODE",
    "`impersonation`: the credentials may impersonate each k9w user, so the cluster's own RBAC checks every request and its audit log names the user. `shared identity`: they may not, so every user calls the cluster as the kubeconfig and k9w enforces the roles itself; the cluster's audit log shows only the kubeconfig's name (k9w's audit log has the user). Roles above what the kubeconfig can do (its ceiling) are greyed out in the access table. `-` until the first check.",
  ],
  ["STATUS", "`ok`: the last check reached the cluster. `unreachable`: it did not (see LAST ERROR). `unknown`: the first check has not finished."],
  ["VERSION", "The Kubernetes version the cluster reports; `-` before the first check."],
  ["NODES", "Ready nodes out of all of them; `-` when the nodes cannot be listed (a shared identity without the right, or no check yet)."],
  ["CPU, MEM", "How much of the nodes' CPU and memory is in use; `-` when the cluster has no metrics server or k9w may not read it."],
  ["LATENCY", "How long the last check took to answer, in milliseconds."],
  ["ACCESS", "How many rows the access table has: who may use the cluster, in how many listed namespaces, and how many rows are above the kubeconfig's ceiling."],
  [
    "RBAC",
    "`ok`: the RBAC manifest applied on the cluster matches the access table. `out of date`: the table changed since; view it with `y`, apply it with kubectl as the cluster's administrator, then record it as applied. `n/a`: a shared identity, nothing to apply.",
  ],
  ["UPDATED", "When the cluster's settings were last changed in k9w."],
  ["LAST ERROR", "The first line of the last failed check; the full text shows above the table for the row under the cursor. `-` when the last check passed."],
];

/** Admin > Clusters: the words the section uses. */
export const CLUSTER_TERMS: Row[] = [
  ["Primary cluster", "The cluster k9w runs with (`default`). Its connection is the kubeconfig and context settings; it cannot be deleted here."],
  ["Access table", "Who may use a cluster (`x`): users or groups, each with a role, on all namespaces or a list. People not named do not see the cluster."],
  ["RBAC manifest", "The Kubernetes roles and bindings that let k9w impersonate the users of the access table. A cluster's administrator applies it on that cluster."],
  ["Ceiling", "With a shared identity: the highest role the kubeconfig can back, per namespace. A row above it is kept but capped."],
  ["Save anyway", "Saves a cluster whose connection test failed, for example one that is down for now."],
];

/** Admin > Users: each column and the values it can show. */
export const USER_COLUMNS: Row[] = [
  ["NAME", "The account; `(*)` marks your own. In the groups tree a group row reads `▾ name (members)` and its members hang under it."],
  ["GROUPS", "The flat list: the groups of the account, which give its rights."],
  ["ACCESS", "The groups tree, on a group row: the role and namespaces the group's RBAC binding gives on the primary cluster. `⚠ no RBAC binding`: the group gives nothing yet."],
  ["2FA", "`enrolled`: an authenticator app or a passkey is set up. `not set up`: the account sets one up at its next sign-in."],
  ["RECOVERY CODES", "How many one-time recovery codes the account has left."],
  [
    "STATUS",
    "A user: `Active`; `Pending 2FA` (no second factor yet); `Link pending` or `Link expired` (has not used its sign-up or password link); `Disabled` (cannot sign in); `, sign-in wait` when failed sign-ins slow it down (`u` clears it). A group: `Bound`, `No binding` or `RBAC error`.",
  ],
];
