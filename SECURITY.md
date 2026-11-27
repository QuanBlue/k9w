# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately. Do not open a public issue.

Use GitHub private vulnerability reporting: go to the repository's Security tab, choose "Report a vulnerability", and describe the problem. Include the affected version or commit, steps to reproduce, and the impact you expect.

## Supported versions

No version has been released yet. The project is in early development (milestone M0), so only the `main` branch is considered, and nothing in it should be deployed to a shared environment.

## Security posture in brief

w9s can read Secrets and open shells in a cluster, so it is designed to be secure by default:

- Read-only by default. Exec, Secret reveal and port forwarding are off unless enabled, and a disabled feature is refused by the backend.
- Kubernetes RBAC decides what each user may do. w9s adds no authorization layer of its own.
- The WebSocket upgrade is rejected unless the `Origin` header exactly matches the configured external URL.
- No telemetry and no outbound calls other than to the Kubernetes API server.

At M0 only dev mode exists. It has no login and acts with your kubeconfig identity, so it binds to `127.0.0.1` only and must never be exposed. Authentication, impersonation and in-cluster deployment arrive in M2.

Details, and a list of what is not implemented yet, are in [docs/security.md](docs/security.md).
