# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately. Do not open a public issue.

Use GitHub private vulnerability reporting: go to the repository's Security tab, choose "Report a vulnerability", and describe the problem. Include the affected version or commit, steps to reproduce, and the impact you expect.

## Supported versions

The first tagged release is v0.1.0. The project is in early development: fixes go to the default branch (and the `edge` image built from it) and into the next release; older releases are not patched. In-cluster mode has been tested on kind only, and k9w has had no independent security review or penetration test.

## Security posture in brief

k9w can read Secrets, change objects and open shells in a cluster, so it is designed to be secure by default:

- Read-only by default. Writes need `--read-only=false`, the shell `--feature-exec`, Secret reveal `--feature-secret-reveal`, the AI assistant `--feature-ai`, port forwarding `--feature-port-forward`. A disabled feature is refused by the backend, not only hidden in the UI.
- Login uses local accounts with argon2id passwords and a second factor, TOTP or a passkey (WebAuthn). Sessions are sealed, `HttpOnly`, `Secure` and `SameSite=Strict` cookies with idle and absolute timeouts. State-changing requests need a CSRF token, and the WebSocket upgrade needs an `Origin` that exactly matches the configured external URL.
- Every Kubernetes request made for a user is impersonated as one fixed user, `k9w:install:<name>`, with the allowlisted groups the cluster's access table gives that account (the account's name travels in the `k9w.io/user` extra), and Kubernetes RBAC decides what it may do. k9w adds its own refusals on top (feature flags, protected namespaces, the limits of a k9w cluster admin). The exception is a remote cluster whose credentials cannot impersonate: every user calls it as the kubeconfig, and k9w itself [enforces the roles](docs/security.md#shared-identity).
- Administering k9w is for the group `k9w:super-admin`; a k9w cluster admin manages only the accounts and settings its own clusters allow.
- With login on, writes, shells, Secret reveals and new port forwards need a TOTP or passkey verification within the last 15 minutes, and admin changes one within the last 5. Secret values are masked on the server in YAML and describe views.
- Logins, second-factor events, writes, Secret reveals, shells, port forwards, and account, settings, cluster and assistant changes are written to an audit log on standard output.
- Volume statistics (`--volume-stats`, off by default) read the used space of volumes from the kubelets with a dedicated token that can list nodes and read `nodes/stats` and nothing else, never the `nodes/proxy` permission that also allows running commands in pods. The kubelet certificate is verified unless a stats-only token is used with an explicit `--volume-stats-insecure-skip-tls-verify`; see [docs/security.md](docs/security.md#volume-statistics).
- Port forwarding (off by default) serves the HTTP pages of one pod port from k9w under a random link. The link alone is the credential: whoever has it can use that port until the forward ends, at the latest with the login session. The pages run in a sandbox without an origin and no cookie crosses in either direction. What remains is listed in [docs/security.md](docs/security.md#port-forwarding).
- No telemetry. k9w calls the Kubernetes API servers you configure. The one other outbound call is the AI assistant's, which is off unless `--feature-ai` is given; it then sends cluster data the user can read to the model provider an administrator configured, or to the one behind a user's own key. API keys set on the web are stored encrypted and are write-only; see the assistant section of [docs/security.md](docs/security.md) for what that does and does not protect.

Modes: dev mode has no login and acts with your kubeconfig identity, so it binds to `127.0.0.1` only and must never be exposed. Local mode (login on a workstation) is for development and testing. In-cluster mode (Helm chart or Kustomize) needs TLS in front of it; it runs as one replica by default and [can run several](docs/security.md#replicas). OIDC and passwordless sign-in do not exist yet. Published images are signed with cosign (keyless); [docs/security.md](docs/security.md#verify-the-image) says how to verify them, their SBOM and provenance, and the [Helm chart of a release](docs/security.md#verify-the-chart).

The threat model, how each control works, and the full list of what is not implemented or not verified are in [docs/security.md](docs/security.md).
