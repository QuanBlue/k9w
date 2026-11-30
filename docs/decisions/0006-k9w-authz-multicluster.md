# 0006 — k9w authorization, admin accounts and multiple clusters

Status: accepted (revised 2026-11-29)
Date: 2026-11-28

> Note (2026-11-29): this proposal was not built as written. k9w has no authorization layer of its own, no `direct` access mode and no per-cluster roles: on every cluster Kubernetes RBAC decides, through impersonation. What was built (the admin console, remote clusters with allowed groups, protected namespaces) is described in [api.md](../api.md#appendix-g-several-clusters) and [security.md](../security.md#remote-clusters).

## Context

k9w impersonates `k9w:<user>` with groups such as `k9w:viewer|editor|admin`, and Kubernetes RBAC decides every request. The new requirements:

- an admin manages accounts and their groups in the UI;
- an admin adds clusters from a kubeconfig, and monitors them;
- users only see the clusters they are given;
- TOTP is mandatory, and a login lasts 12 hours.

Audit run-1 also found that `k9w:editor`, bound to the cluster-wide `edit` role, could reach k9w's own namespace, and from there its keys and ServiceAccount.

The first draft of this ADR (2026-11-28) proposed a k9w authorization layer with per-cluster roles (`viewer`, `editor`, `operator`) and a `direct` access mode. On 2026-11-29 the owner chose to keep Kubernetes RBAC as the only authorization layer instead. The decision below is what was built.

## Decision

1. **Kubernetes RBAC stays the authorization layer.** k9w impersonates the user with their k9w groups on every cluster; each cluster's RBAC decides what a group may do. There is no `direct` mode: a cluster credential must be able to impersonate.
2. **Clusters.** An admin adds a cluster with a kubeconfig (one context), a token or a client certificate. Each cluster has `allowedGroups`: only those groups (and `k9w:admin`) see it; none listed means admins only (fail closed). The UI addresses a cluster as `/c/<id>/…`; the API takes `?cluster=` or `X-K9w-Cluster`. `GET /api/admin/clusters/{id}/rbac.yaml` gives a ready RBAC manifest for the target cluster.
3. **Credential storage.** Cluster credentials are sealed with the key material of `users.keys.json` (or Secret `k9w-keys`), with the cluster id, server and insecure flag as additional data. Local mode stores `clusters.json`; in-cluster, Secret `k9w-clusters`. The API never returns a credential.
4. **Kubeconfig validation.** Refused: `exec` and `auth-provider` plugins, file paths, basic auth, preset impersonation, `proxy-url`, `tokenFile`; http and `insecure-skip-tls-verify` only with an explicit `insecure`. The connection is tested before saving.
5. **SSRF.** Link-local (cloud metadata) and unspecified addresses are always refused; loopback and k9w's own API server are refused by default (`--cluster-allow-cidrs`, `--cluster-deny-cidrs` adjust). The check runs when saving and again when dialing, against DNS rebinding.
6. **Protected namespaces.** On the cluster k9w runs in, its own namespace (plus `--protected-namespaces`) is reachable only by `k9w:admin`: reads, writes, logs, exec, Helm and the assistant. Non-admins cannot write roles or bindings through k9w on any cluster. The chart binds editors with a least-privilege role without Secrets, per namespace (`rbac.namespaces`).
7. **Integrity.** User records and `settings.json` carry an HMAC under a dedicated integrity key; a record changed outside k9w is refused (the account is disabled) and audited.
8. **TOTP is mandatory.** `--require-2fa` is gone; setting it to `false` refuses to start. Accounts an admin creates get a one-time temporary password and must change it, then enroll TOTP, at the first login.
9. **Session lifetime.** The absolute timeout defaults to 12h and cannot be set higher; the idle timeout defaults to 12h. `/api/me` reports `expiresAt`; the UI warns 10 minutes before. Revoked sessions are stored, so a logged-out cookie stays refused after a restart.
10. **Admin actions** need CSRF, `k9w:admin` and, for mutations, a step-up within 5 minutes; each one is audited. An admin cannot change their own account in the console, so the last admin cannot remove themselves. The first admin is created with the CLI.
11. **Monitoring.** Each cluster is polled every 60 s (readyz, version, nodes ready/total, CPU and memory from metrics.k8s.io, latency, last error); admins see the details, users see online or offline. Up and down changes are audited.

## Consequences

- A compromised admin account exposes every added cluster. Keep admins few and use a dedicated host.
- Per-cluster roles come from each cluster's RBAC for the k9w groups; the generated `rbac.yaml` is the starting point.
- Per-user, per-cluster role bindings and per-namespace scopes are not built; groups plus `allowedGroups` cover the current needs.

Plan: [docs/plans/login-rbac-multicluster.md](../plans/login-rbac-multicluster.md).
