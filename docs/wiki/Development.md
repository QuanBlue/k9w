# Development

> The stack, make targets, tests and CI workflows.

**On this page:** [Stack](#stack) · [Make targets](#make-targets) · [Frontend without a cluster](#frontend-without-a-cluster) · [End-to-end tests](#end-to-end-tests) · [Deployment tests](#deployment-tests) · [CI](#ci)

Reference: [docs/development.md](https://github.com/QuanBlue/k9w/blob/master/docs/development.md), [architecture](https://github.com/QuanBlue/k9w/blob/master/docs/architecture.md), [API](https://github.com/QuanBlue/k9w/blob/master/docs/api.md), [decision records](https://github.com/QuanBlue/k9w/tree/master/docs/decisions).

## Stack

| Layer | Technology |
|---|---|
| Backend | Go 1.27, client-go, Kubernetes Table API |
| Frontend | SolidJS 1.9, Vite, TypeScript |
| Transport | HTTP API and one WebSocket per tab |
| Packaging | One static binary with `go:embed`; distroless non-root image; Helm and Kustomize |

Needs Go 1.27+ and Node 22+.

<p align="center">
<img src="images/pulses.png" alt="Pulses dashboard" width="800"><br>
<em>Pulses (<code>:pulses</code>) against the kind cluster of the end-to-end tests.</em>
</p>

## Make targets

```sh
make dev     # server (dev mode, shell on) on 127.0.0.1:8080 + Vite on localhost:5173
make build   # bin/k9w with the frontend embedded
make test    # Go tests (race) and frontend tests
make lint    # gofmt, go vet, staticcheck, tsc --noEmit
make size    # fail if the initial JS exceeds 150 KB gzipped (after a build)
make vuln    # govulncheck and npm audit
make e2e     # browser tests against a kind cluster
make bench   # large-cluster benchmark on a kwok cluster
make image   # container image and size check
make help    # all targets
```

## Frontend without a cluster

In `web/`:

```sh
npm run mock                                          # mock backend on port 18080
K9W_BACKEND=http://127.0.0.1:18080 npm run dev        # second terminal
```

## End-to-end tests

Playwright drives the real `bin/k9w` against a kind cluster, in several server modes (dev, local, write, port forward, passkey, backup, AI with a fake model server, and more).

```sh
make e2e
E2E_KUBECONFIG=/path/to/kind.kubeconfig make e2e
hack/e2e/run.sh local                # one mode, binary already built
```

> [!CAUTION]
> The script refuses a context not named `kind-*`, because the fixtures bind `k9w:admin` to `cluster-admin`.

Requirements and details: [hack/e2e/README.md](https://github.com/QuanBlue/k9w/blob/master/hack/e2e/README.md).

## Deployment tests

| Script | Checks |
|---|---|
| `hack/helm-lint.sh` | Lint, renders, refused inputs, Kustomize overlays |
| `hack/kind-install-e2e.sh` | Install on kind behind Envoy Gateway, upgrade, rollback |
| `hack/uninstall-e2e.sh` | Nothing is left after uninstall |
| `hack/replicas-it.sh` | Shared state between replicas |
| `hack/objbackup-it.sh` | Scheduled backups against MinIO |

## CI

| Workflow | Does |
|---|---|
| `ci.yml` | Lint, tests, bundle size, vulnerability checks, Helm and Kustomize drift |
| `e2e.yml` | Browser e2e on kind (nightly, and before publishing) |
| `image.yml` | Builds, and publishes the signed image only when CI and e2e pass |
| `release.yml`, `chart.yml` | GitHub release and OCI chart, on tags |
| `vuln.yml` | Weekly vulnerability check |
| `pages.yml` | The website |

If you change the chart, run `make kustomize`: CI fails when the base and the chart disagree.

See [Releases](Releases) for how to publish a version.

---

<div align="center">

[← Security](Security) &nbsp;|&nbsp; [Releases →](Releases)

</div>
