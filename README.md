# w9s

k9s for the browser: a keyboard-first Kubernetes web UI. Single binary, <40MB RAM, secure by default.

w9s is for DevOps and SRE people who like the k9s workflow and want it from a browser, deployed inside the cluster. It is a Go backend with a SolidJS frontend embedded in the same binary.

## Status

Early development. The project is at milestone M0 (skeleton).

- Only dev mode works. It uses your local kubeconfig, has no login, and binds to `127.0.0.1` only.
- In-cluster mode with login arrives in M2. Until then the binary refuses to start in that mode.
- There is no container image, Helm chart or release yet.
- The memory and size figures in this README are design targets. They have not been measured yet.

Do not expose dev mode to a network. See [docs/security.md](docs/security.md).

## Three properties that outrank features

When a feature conflicts with one of these, the feature loses or gets redesigned.

1. **Lightweight.** Target: idle RSS under 40 MB, container image under 25 MB, runs with `requests: 20m CPU / 32Mi` and `limits: 128Mi`.
2. **Keyboard-first.** Every action is reachable without a mouse, using k9s conventions.
3. **Secure by default.** w9s can read Secrets and open shells in a cluster, so defaults are read-only, nothing sensitive is cached or logged, and every risky capability is opt-in.

## What works today (M0)

- A pod list for one namespace, loaded through the Kubernetes Table API with a live watch.
- A virtualized table, so only visible rows are in the DOM.
- URLs of the form `/ns/<namespace>/<resource>`.
- Keyboard navigation, a `/` filter and a `:` command bar (see below).

Nothing else is implemented. In particular there is no describe, YAML, logs, shell, edit or delete yet.

## Quick start (dev mode)

Requirements: Go 1.27.4 or newer (an older 1.21+ toolchain downloads it on first build), Node 22 or newer, npm, and a working kubeconfig. To use a kubeconfig other than the default, pass it with `=`: `--dev-kubeconfig=/path/to/config`.

Build one static binary with the frontend embedded:

```sh
make build
./bin/w9s serve --dev-kubeconfig
```

Then open the address the server prints, which is on `127.0.0.1:8080`. The server prints a warning that login is skipped. It acts with the identity from your kubeconfig and refuses to bind any other address.

For development with hot reload:

```sh
make dev
```

This runs the Go server in dev mode on `127.0.0.1:8080` and Vite on `http://localhost:5173` with a proxy to it. Open the Vite address.

Other targets: `make test`, `make lint`, `make size`, `make help`.

## Keys available in M0

| Key | Action |
|---|---|
| `j` `k`, `↓` `↑` | move down / up |
| `g` `G` | jump to top / bottom |
| `Ctrl-f` `Ctrl-b` | page down / up |
| `/` | filter (substring; a `!` prefix inverts) |
| `:` | command bar: `:pods`, `:ns` |
| `Esc` | leave the filter or command bar |

The full reference, including what arrives in later milestones, is in [docs/keybindings.md](docs/keybindings.md).

## Roadmap

| Milestone | Scope |
|---|---|
| M0 | Skeleton: single binary, dev mode, pod list with live watch, core keys. Current. |
| M1 | Read-only browser: any resource including CRDs, describe, YAML with Secrets masked, logs, drill-down, reconnect, a published benchmark. |
| M2 | Local accounts with TOTP, impersonation, in-cluster deployment with a Helm chart and Kustomize base, security documentation. |
| M3 | Write actions behind feature flags: edit, delete, scale, restart, shell, Secret reveal. Step-up and audit on all of them. |
| M4 | Release: multi-arch image, OCI chart, signatures, SBOM, install guide. |

## Non-goals

No Helm release management, metrics charts, plugin system or multi-tenant features. No database; state lives in Kubernetes Secrets. No authorization layer of our own, because Kubernetes RBAC decides what a user may do. No telemetry, update checks or outbound calls other than to the Kubernetes API server. No assets loaded from a CDN.

## Documentation

- [docs/architecture.md](docs/architecture.md): how w9s is built and why it stays small.
- [docs/keybindings.md](docs/keybindings.md): key reference by milestone.
- [docs/api.md](docs/api.md): HTTP and WebSocket contract.
- [docs/security.md](docs/security.md): security posture (stub until M2).
- [docs/decisions/](docs/decisions/README.md): architecture decision records.
- [docs/ideas.md](docs/ideas.md): parking lot for out-of-scope ideas.
- [SECURITY.md](SECURITY.md): how to report a vulnerability.

## License

Apache-2.0. See [LICENSE](LICENSE).
