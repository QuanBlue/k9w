<div align="center">

<img src="assets/social-preview.png" alt="k9w: k9s for the browser, a keyboard-first Kubernetes web UI" width="100%">

# k9w

**k9s for the web: the keyboard-first k9s workflow for Kubernetes, in a browser tab.**<br>
One static binary with a Go backend and an embedded SolidJS frontend, deployed inside your cluster.<br>
Under 40 MB RAM. Read-only and secure by default. No CDN, no telemetry.

[![Stars](https://img.shields.io/github/stars/QuanBlue/k9w?color=f6cf8f)](https://github.com/QuanBlue/k9w/stargazers)
[![Forks](https://img.shields.io/github/forks/QuanBlue/k9w)](https://github.com/QuanBlue/k9w/network/members)
[![Last Commit](https://img.shields.io/github/last-commit/QuanBlue/k9w)](https://github.com/QuanBlue/k9w/commits)
[![CI](https://github.com/QuanBlue/k9w/actions/workflows/ci.yml/badge.svg)](https://github.com/QuanBlue/k9w/actions/workflows/ci.yml)
[![Image](https://github.com/QuanBlue/k9w/actions/workflows/image.yml/badge.svg)](https://github.com/QuanBlue/k9w/actions/workflows/image.yml)
[![License](https://img.shields.io/badge/license-Apache--2.0-0a64d8)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)
![SolidJS](https://img.shields.io/badge/SolidJS-1.9-2C4F7C?logo=solid&logoColor=white)
![Kubernetes](https://img.shields.io/badge/Kubernetes-Table%20API-326CE5?logo=kubernetes&logoColor=white)
![Docker](https://img.shields.io/badge/image-distroless-2496ED?logo=docker&logoColor=white)

**[Website](https://k9w.thanhquan.dev/)** · [Demo & Screenshots](docs/demo) · [Docs](docs/architecture.md) · [Issues](https://github.com/QuanBlue/k9w/issues)

<p align="center">
  <img src="docs/demo/assets/demo.gif" alt="k9w demo: navigate a 10,000-pod list with j/k, filter with /, switch namespace with :ns, open help with ?" width="800">
</p>

</div>

> [!WARNING]
> **Early development (milestone M0).** Only dev mode works: it uses your local kubeconfig, has no login and binds to `127.0.0.1` only. Do not expose it to a network. In-cluster mode with login arrives in M2. See [docs/security.md](docs/security.md).

## Why k9w

- **The k9s workflow, in a browser.** Same keys, same muscle memory: `j`/`k`, `/` to filter, `:` for commands. Every action works without a mouse.
- **Lightweight.** Measured in M0: 5.5 MiB container image, about 15 MB RSS with one viewer, 12.9 KB gzipped initial JS. Targets: idle RSS under 40 MB, image under 25 MB, runs with `requests: 20m CPU / 32Mi`.
- **Secure by default.** Read-only defaults, nothing sensitive cached or logged, every risky capability opt-in. Kubernetes RBAC decides what a user may do; k9w adds no authorization layer of its own.
- **Self-contained.** One binary, no database, no CDN assets, no telemetry, no outbound calls except to the Kubernetes API server (and, only if you turn on the [AI assistant](#ai-assistant), the model provider you configure).

## Features

**Available now (M0)**

- [Live pod list](docs/demo#pod-list) for a namespace, loaded through the Kubernetes Table API with a live watch.
- Virtualized table: only visible rows are in the DOM, so 10,000 pods scroll smoothly.
- [Filter](docs/demo#filter) with `/` (substring; a `!` prefix inverts the match).
- [Command bar](docs/demo#command-bar) with `:` (`:pods`, `:ns`) and a namespace picker.
- [Help overlay](docs/demo#help) with `?`, and `w` to toggle wide columns.
- Deep-linkable URLs of the form `/ns/<namespace>/<resource>`.

**Coming next**

- **M1:** any resource including CRDs, describe, YAML with Secrets masked, logs, drill-down.
- **M2:** local accounts with TOTP, impersonation, in-cluster deployment with Helm and Kustomize.
- **M3:** edit, delete, scale, restart, shell and Secret reveal, behind feature flags with step-up and audit.

<table>
  <tr>
    <td><img src="docs/demo/assets/screenshot-pods.png" alt="Pod list with 10,000 pods"></td>
    <td><img src="docs/demo/assets/screenshot-filter.png" alt="Filter active with the text crash"></td>
  </tr>
  <tr>
    <td><img src="docs/demo/assets/screenshot-command.png" alt="Command bar with :ns typed"></td>
    <td><img src="docs/demo/assets/screenshot-help.png" alt="Help overlay listing the keys"></td>
  </tr>
</table>

**[Every feature in detail, with screenshots →](docs/demo)**

## Quick start

### Container image

Every push to the default branch publishes `ghcr.io/quanblue/k9w:edge` (linux/amd64 and linux/arm64), and every `v*` tag publishes versioned tags such as `:0.1.0`. In-cluster mode is not usable until M2, so for now the image is for trying out the build:

```sh
docker run --rm ghcr.io/quanblue/k9w:edge version
```

### Build from source (dev mode)

Requirements: Go 1.27.4 or newer (an older 1.21+ toolchain downloads it on first build), Node 22 or newer, npm, and a working kubeconfig.

```sh
git clone https://github.com/QuanBlue/k9w
cd k9w
make build
./bin/k9w serve --dev-kubeconfig
```

Open the address the server prints (`127.0.0.1:8080`). The server warns that login is skipped: it acts with the identity from your kubeconfig and refuses to bind any other address. To use a different kubeconfig, pass it with `=`: `--dev-kubeconfig=/path/to/config`.

## AI assistant

An assistant that investigates a broken workload for you. Ask "why is this pod failing?" and it reads the object, its events, logs, usage and Helm history through the same identity and permissions you have, explains the cause with the evidence, and may ask you a question. It cannot change anything. A fix is a proposal: a card with the real current state and the exact change, which you confirm (with a TOTP step-up and the same checks as any write) or reject. Details: [ADR 0008](docs/decisions/0008-ai-assistant.md) and [docs/security.md](docs/security.md#ai-assistant).

**Cluster data you can read (YAML, events, logs, metrics, Helm values) is sent to the model provider you configure.** A filter removes common credential patterns first, but it is best effort. It is off by default.

Turn it on with `--feature-ai` (`K9W_FEATURE_AI`) and a configuration file, `--ai-config` (`K9W_AI_CONFIG`). The file holds no key; it names a file or an environment variable that does. With accounts (local and in-cluster mode) the file is optional: an admin can set up providers, models, limits and API keys in the admin console instead (section AI, `:aiadmin`), and a configuration saved there replaces the file. Users can add an API key of their own where the admin allows it (`:aikeys`). Anthropic:

```yaml
providers:
  - id: claude
    type: anthropic
    apiKeyEnv: ANTHROPIC_API_KEY
    models:
      - {id: claude-opus-5-5, label: Claude Opus 5.5}
      - {id: claude-haiku-5-5, label: Claude Haiku 5.5}
allowedGroups: [k9w:editor, k9w:admin]   # the default
```

A local OpenAI-compatible endpoint (Ollama, vLLM, LM Studio, OpenRouter, LiteLLM, Groq, ...). Use the type
`openai-compatible`: `baseURL` is required and the key is optional. In the admin console (AI section), the
models are loaded from the server as soon as the base URL (and key) are entered:

```yaml
providers:
  - id: local
    type: openai-compatible
    baseURL: http://ollama.ai.svc:11434/v1
    allowInsecure: true      # http:// needs this
    redact: false            # your own model; the secret filter is optional
    models:
      - {id: qwen3-coder, label: Qwen (self-hosted)}
```

```sh
ANTHROPIC_API_KEY=... ./bin/k9w serve --dev-kubeconfig --feature-ai --ai-config ai.yaml
./bin/k9w ai check --ai-config ai.yaml   # one tiny request per model; exit 0 when all answer
```

In a cluster, set the `ai` values of the Helm chart ([docs/deploy.md](docs/deploy.md#ai-assistant)); `ai.config` is optional there too. Cost limits are off by default (`limits`, and per group, per user and for personal keys: `groupLimits`, `userLimits`, `ownKeyLimits`); set a spending cap at the provider.

Keys: `a` opens the panel in a list, describe, YAML or logs view; `:ai` opens it full screen. `Enter` sends, `Esc` leaves the input, `Ctrl-c` stops, `1`-`4` answer a question, `y` / `n` confirm or reject a proposal, `m` picks the model, `Ctrl-l` starts a new conversation. See [docs/keybindings.md](docs/keybindings.md#assistant-a-ai).

## Keys

| Key | Action |
|---|---|
| `j` `k`, `↓` `↑` | move down / up |
| `g` `G` | jump to top / bottom |
| `Ctrl-f` `Ctrl-b` | page down / up |
| `/` | filter (substring; a `!` prefix inverts) |
| `:` | command bar: `:pods`, `:ns` |
| `w` | toggle wide columns |
| `?` | help |
| `Esc` | leave the filter, command bar or help |

The full reference, including keys planned for later milestones, is in [docs/keybindings.md](docs/keybindings.md).

## Development

```sh
make dev     # Go server (dev mode) on 127.0.0.1:8080 + Vite on localhost:5173 with hot reload
make test    # Go tests (race) and frontend tests
make lint    # gofmt, go vet, staticcheck, tsc --noEmit
make size    # fail if the initial JS bundle exceeds 150 KB gzipped
make vuln    # govulncheck and npm audit
make image   # build the container image and check it is under 25 MB
make icons   # regenerate favicons from assets/logo.svg (needs ImageMagick)
make help    # all targets
```

To work on the frontend without a cluster, `npm run mock` in `web/` starts a mock backend with about 10,000 simulated pods.

### CI/CD

| Workflow | Trigger | What it does |
|---|---|---|
| [ci.yml](.github/workflows/ci.yml) | push, pull request | Go lint and race tests, frontend typecheck, tests, build and bundle-size gate, govulncheck and npm audit. |
| [image.yml](.github/workflows/image.yml) | push to `main`/`master`, `v*.*.*` tags, PRs touching the build | Builds the image, fails if it is over 25 MiB, smoke-tests `k9w version`, then pushes a multi-arch image with SBOM and provenance to `ghcr.io/quanblue/k9w`. PRs build without pushing. |
| [pages.yml](.github/workflows/pages.yml) | push touching `site/` or assets | Publishes the landing page in [`site/`](site) to GitHub Pages. |

To release, push a semver tag: `git tag v0.1.0 && git push origin v0.1.0`.

## Tech Stack

| Layer | Technology |
|---|---|
| Backend | Go 1.27, client-go, Kubernetes Table API with `includeObject=Metadata` |
| Frontend | SolidJS 1.9, Vite, TypeScript, a custom virtualized table |
| Transport | HTTP API and one WebSocket per tab for watch events |
| Packaging | One static binary with the frontend embedded via `go:embed`; distroless, non-root image |
| CI/CD | GitHub Actions, Docker Buildx, GHCR, GitHub Pages |

## Roadmap

| Milestone | Scope |
|---|---|
| **M0** | Skeleton: single binary, dev mode, pod list with live watch, core keys. **Current.** |
| M1 | Read-only browser: any resource including CRDs, describe, YAML with Secrets masked, logs, drill-down, reconnect, a published benchmark. |
| M2 | Local accounts with TOTP, impersonation, in-cluster deployment with a Helm chart and Kustomize base, security documentation. |
| M3 | Write actions behind feature flags: edit, delete, scale, restart, shell, Secret reveal. Step-up and audit on all of them. |
| M4 | Release: OCI chart, signatures, install guide. |

**Non-goals:** Helm release management, metrics charts, a plugin system, multi-tenant features, a database, telemetry.

## Documentation

| Document | Contents |
|---|---|
| [docs/demo](docs/demo) | Feature tour with screenshots. |
| [docs/architecture.md](docs/architecture.md) | How k9w is built and why it stays small. |
| [docs/keybindings.md](docs/keybindings.md) | Key reference by milestone. |
| [docs/api.md](docs/api.md) | HTTP and WebSocket contract. |
| [docs/security.md](docs/security.md) | Security posture (stub until M2). |
| [docs/deploy.md](docs/deploy.md) | Helm and Kustomize install, values, the AI assistant in a cluster. |
| [docs/decisions/](docs/decisions/README.md) | Architecture decision records. |
| [docs/ideas.md](docs/ideas.md) | Parking lot for out-of-scope ideas. |
| [SECURITY.md](SECURITY.md) | How to report a vulnerability. |

## License

Apache-2.0. See [LICENSE](LICENSE).

If k9w saves you a terminal tab, a ⭐ on GitHub helps a lot!

k9w is an independent project. It is inspired by the k9s workflow but is not affiliated with or endorsed by the k9s project.

## Star History

<a href="https://www.star-history.com/?repos=QuanBlue%2Fk9w&type=date&legend=top-left">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=QuanBlue/k9w&type=date&theme=dark&legend=top-left" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=QuanBlue/k9w&type=date&legend=top-left" />
   <img alt="Star History Chart" src="https://api.star-history.com/chart?repos=QuanBlue/k9w&type=date&legend=top-left" />
 </picture>
</a>

---

<div align="center">

GitHub [@QuanBlue](https://github.com/QuanBlue) · Email [quannguyenthanh558@gmail.com](mailto:quannguyenthanh558@gmail.com)

</div>
