# 0006 — k9w authorization, admin accounts and multiple clusters

Status: proposed
Date: 2026-11-28

> Note (2026-11-29): this proposal was not built as written. k9w has no authorization layer of its own, no `direct` access mode and no per-cluster roles: on every cluster Kubernetes RBAC decides, through impersonation. What was built (the admin console, remote clusters with allowed groups, protected namespaces) is described in [api.md](../api.md#appendix-g-several-clusters) and [security.md](../security.md#remote-clusters).

## Context

Until now, k9w has had no authorization layer of its own. It impersonates `k9w:<user>` with groups `k9w:viewer|editor|admin`, and Kubernetes RBAC decides every request. Accounts are managed with the `k9w user` CLI, and k9w serves one cluster.

The new requirements:

- an admin manages accounts and their roles in the UI;
- an admin adds clusters by uploading a kubeconfig, and those clusters have no RBAC bindings for `k9w:*`;
- an admin sees every cluster, and other users see only the clusters they are given, as viewer, editor or operator;
- TOTP is mandatory, and a login lasts 12 hours.

Audit run-1 also found that `k9w:editor`, bound to the cluster-wide `edit` role, can reach k9w's own namespace, and from there its keys and ServiceAccount.

## Decision

1. **k9w authorizes every request itself.** Before any Kubernetes call, over HTTP and over every WebSocket `sub`, `logs` and `exec`, the server checks `(user, cluster, action)` against the stored roles. This supersedes the rule that RBAC is the only authorization layer (architecture.md, security.md).
2. **Each cluster has an access mode.**
   - `impersonate` (default): the cluster's credential may only impersonate, and cluster RBAC is a second check. k9w generates the RBAC manifest.
   - `direct`: k9w uses the cluster's credential as it is, and the check in point 1 is the only one. The UI warns about this mode.
3. **Roles.**
   - `admin` is a flag on the account. It grants every cluster and every action, plus account and cluster management.
   - For one cluster, a user gets `viewer` (read and logs), `editor` (viewer plus apply, scale and restart) or `operator` (editor plus delete and kill).
   - `exec` and `secretReveal` are granted per cluster, and the server's feature flags must also allow them.
   - Bindings are per cluster only. Per-namespace bindings are deferred.
4. **Protected namespaces.** Each cluster has a list of protected namespaces. The default list is k9w's own namespace, `kube-system`, `kube-public` and `kube-node-lease`. In these namespaces non-admins can only read, and Secrets stay masked. Only admins may write cluster-scoped objects.
5. **Clusters are stored like accounts.** Each cluster is one record in the existing compare-and-swap backends: a Secret `k9w-cluster-<id>` in-cluster, or a file in local mode.
   - The kubeconfig is encrypted with AES-256-GCM under a new `cluster-key`, with the cluster ID as additional data.
   - The kubeconfig is write-only: the API never returns it.
   - The cluster k9w starts with is registered as `local`.
6. **Kubeconfig validation.** A kubeconfig is refused if it has any of the following:
   - an `exec` or `auth-provider` plugin;
   - a path to a file;
   - `insecure-skip-tls-verify`;
   - impersonation already set;
   - basic auth;
   - `proxy-url`;
   - a non-HTTPS server;
   - a server on a loopback, link-local or k9w-own address, unless that address is allowed with `--cluster-allow-cidrs`.

   Its size is capped at 64 KiB. The connection is tested before the cluster is saved.
7. **TOTP is mandatory.** `--require-2fa` is removed, and a configuration that sets it to `false` refuses to start. Accounts that an admin creates must change their password and enroll TOTP at the first login.
8. **Session lifetime.** A login lasts 12 hours: the absolute timeout defaults to 12h and cannot be set higher. The idle timeout defaults to the absolute value, so one login works for the whole 12 hours. It can still be lowered.
9. **Admin actions.** Every admin mutation needs the CSRF token, the admin flag and a step-up within the last 5 minutes, and each one is audited.
   - The last active admin cannot be deleted, disabled or demoted.
   - Changing a user's roles, password or TOTP raises their session epoch.
   - The first admin can only be created with the CLI. There is no default account.

## Consequences

- If an admin account is compromised, every added cluster is exposed. Keep admins few, and use a dedicated host.
- API paths and WebSocket frames gain a cluster ID (`/api/c/{cluster}/...`). The old paths stay as aliases of `local` for one release.
- Existing accounts are migrated:
  - group `k9w:admin` → admin;
  - `k9w:editor` → editor on `local`;
  - `k9w:viewer` → viewer on `local`.

Plan: [docs/plans/login-rbac-multicluster.md](../plans/login-rbac-multicluster.md).
