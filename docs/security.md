# Security

This page is a stub. The full threat model, the e2e-verified impersonation behavior, and the recommendation to enable etcd encryption at rest are M2 work and are not written here yet. A thin threat model written now would be worse than none, so this page only states what is already decided. To report a vulnerability, see [SECURITY.md](../SECURITY.md).

## Dev mode

`w9s serve --dev-kubeconfig` is the only mode that works at M0.

- It uses your local kubeconfig. Every request reaches the cluster with the kubeconfig's own identity, which is often a cluster admin.
- There is no login. Anyone who can reach the port acts as that identity.
- It binds to `127.0.0.1` only and refuses any other address. It prints a warning at startup.

Never expose dev mode: not through a port forward to a shared host, a tunnel, a reverse proxy or a container with a published port. Running it on a shared machine gives every local user your cluster access. Dev mode exists to build and try the UI, nothing else.

## Secure-by-default feature flags

Every flag defaults to the safe value.

| Flag | Default | Effect when off |
|---|---|---|
| `readOnly` | `true` | Write actions are refused. |
| `exec` | `false` | Shell access is refused. |
| `secretReveal` | `false` | Secret values stay masked. |
| `portForward` | `false` | Port forwarding is refused. |

A disabled feature returns 403 from the backend. Hiding a button in the UI is not considered enough. Exec, Secret reveal, delete and apply will additionally require a recent TOTP step-up and write an audit entry (planned, M2 and M3).

## WebSocket Origin check

The `/ws` upgrade is rejected unless the `Origin` header exactly matches the configured external URL. This prevents cross-site WebSocket hijacking and is not optional. In dev mode under `make dev`, the server is started with `--external-url http://localhost:5173`, so the socket opened through the Vite proxy passes the same exact check. Nothing is relaxed for development.

## Planned: impersonation model

Planned for M2. Users are local accounts. For every request made on a user's behalf, w9s sets `Impersonate-User: w9s:<username>` and one `Impersonate-Group` header per group. The Kubernetes ServiceAccount of w9s has only the `impersonate` verb on users and on the allowlisted groups, plus access to its own two Secrets. It cannot read workloads itself. If impersonation headers are ever missing because of a bug, the request must fail with 403 instead of succeeding as w9s.

Groups must come from a configured allowlist (default `w9s:viewer`, `w9s:editor`, `w9s:admin`), checked both at user creation and at request time. Impersonating `system:masters`, any `system:*` group or a ServiceAccount must be impossible, and unit tests will prove each case.

**Kubernetes cannot restrict impersonated usernames by prefix.** RBAC can limit impersonation to named users with `resourceNames`, but the set of users is open-ended, so the ClusterRole cannot say "only names starting with `w9s:`". The `w9s:` prefix that w9s adds in code, which cannot be configured away, is therefore the real control for users. Groups are different: they can be pinned with `resourceNames`, and are limited that way as well as in code.

How the API server treats `system:authenticated` when only some groups are impersonated, and whether API discovery works for a `w9s:viewer`, will be verified by an integration test and the result recorded here. It is not assumed.

## Not implemented yet

- Login, sessions, CSRF tokens, TOTP, recovery codes, step-up (M2).
- Impersonation and the group allowlist (M2).
- Audit log (M2 onward).
- Rate limiting and lockout (M2).
- Security response headers, request size limits and timeouts as specified (M2).
- In-cluster mode, Helm chart, NetworkPolicy and container hardening (M2).
- Secret masking and reveal, exec, edit, delete (M1 to M3).
- Image signing, SBOM, dependency audit gates beyond what CI runs today (M4).
- The full threat model (M2).
