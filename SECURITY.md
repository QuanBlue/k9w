# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately. Do not open a public issue.

Use GitHub private vulnerability reporting: go to the repository's Security tab, choose "Report a vulnerability", and describe the problem. Include the affected version or commit, steps to reproduce, and the impact you expect.

## Supported versions

No version has been released yet. The project is in early development, so only the `main` branch is considered, and nothing in it should be deployed to a shared environment.

## Security posture in brief

k9w can read Secrets and open shells in a cluster, so it is designed to be secure by default:

- Read-only by default. The shell is off unless `--feature-exec` is given. Secret reveal and port forwarding are not implemented, and the server refuses to start with them enabled. A disabled feature is refused by the backend, not only hidden in the UI.
- Login uses local accounts with argon2id passwords and TOTP. Sessions are sealed, `HttpOnly`, `Secure` and `SameSite=Strict` cookies with idle and absolute timeouts. State-changing requests need a CSRF token, and the WebSocket upgrade needs an `Origin` that exactly matches the configured external URL.
- Every Kubernetes request made for a user is impersonated as `k9w:<username>` with allowlisted groups, and Kubernetes RBAC decides what each user may do. k9w adds no authorization layer of its own.
- The shell needs a TOTP verification within the last 15 minutes. Secret values are masked on the server in YAML and describe views.
- Logins, second-factor events, shell start and end and user-management commands are written to an audit log on standard output.
- No telemetry and no outbound calls other than to the Kubernetes API server. The one exception is the AI assistant, which is off unless `--feature-ai` is given; it then sends cluster data the user can read to the model provider named in `--ai-config` or in the admin console. API keys set on the web are stored encrypted and are write-only; see the assistant section of `docs/security.md` for what that does and does not protect.

Modes: dev mode has no login and acts with your kubeconfig identity, so it binds to `127.0.0.1` only and must never be exposed. Local mode (login on a workstation) is for development and testing. In-cluster deployment is not finished: there is no Helm chart or NetworkPolicy, and in-cluster mode has not been run in a real pod. Edit, delete and other write actions, Secret reveal, WebAuthn and OIDC do not exist yet.

The threat model, how each control works, and the full list of what is not implemented or not verified are in [docs/security.md](docs/security.md).
