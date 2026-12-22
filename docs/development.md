# Development


```sh
make dev     # Go server (dev mode, shell on) on 127.0.0.1:8080 + Vite on localhost:5173 with hot reload
make build   # bin/k9w with the frontend embedded
make test    # Go tests (race) and frontend tests
make lint    # gofmt, go vet, staticcheck, tsc --noEmit
make size    # fail if the initial JS bundle exceeds 150 KB gzipped (after a build)
make vuln    # govulncheck and npm audit
make e2e     # browser tests against a kind cluster (see hack/e2e/README.md)
make bench   # large-cluster benchmark on a kwok cluster (see docs/benchmark.md)
make image   # build the container image and run the size check
make help    # all targets
```

To work on the frontend without a cluster, run `npm run mock` in `web/` (a mock backend on port 18080) and, in a second terminal, `K9W_BACKEND=http://127.0.0.1:18080 npm run dev`. Options: the header of [web/mock/server.mjs](../web/mock/server.mjs).

## CI/CD

| Workflow | Trigger | What it does |
|---|---|---|
| [ci.yml](../.github/workflows/ci.yml) | pull request, manual, called by `image.yml` | Go lint and race tests (a failed package runs once more, with a warning, unless it has a data race); frontend typecheck, tests, build and bundle-size gate; govulncheck and npm audit; Helm lint. |
| [e2e.yml](../.github/workflows/e2e.yml) | nightly, manual, called by `image.yml` | The [browser e2e](../hack/e2e/README.md) on a kind cluster, one job per server mode. A failed mode runs once more from the start, with a warning; the traces and server logs of a failed try are uploaded. |
| [image.yml](../.github/workflows/image.yml) | push to `main`/`master`, `v*.*.*` tags, pull requests touching the build, manual | Builds the image, checks its size and smoke-tests `k9w version`. Except on pull requests it also runs `ci.yml` and `e2e.yml`, and only when both pass pushes a multi-arch image to `ghcr.io/quanblue/k9w`, signs it and attests its SBOMs and provenance with cosign (keyless). A version tag on a commit whose default-branch run passed uses that result instead of running both again ([ci-verified.sh](../hack/ci-verified.sh)). On a version tag it then calls `release.yml` and `chart.yml`. |
| [release.yml](../.github/workflows/release.yml) | called by `image.yml` on `v*.*.*` tags | Creates the GitHub release with the version's section of [CHANGELOG.md](../CHANGELOG.md), the packaged Helm chart and its cosign signature, and the [`k9w` program](../README.md#download-the-k9w-program) for six platforms with SBOMs, signed `SHA256SUMS` and build provenance. `make dist` builds the archives locally into `dist/`. |
| [chart.yml](../.github/workflows/chart.yml) | called by `image.yml` on `v*.*.*` tags, manual (a release tag) | Pushes the release's Helm chart to `oci://ghcr.io/quanblue/charts/k9w`, signs it with cosign and pushes the [Artifact Hub](https://artifacthub.io/) metadata. |
| [vuln.yml](../.github/workflows/vuln.yml) | weekly, manual | govulncheck and npm audit of the default branch. |
| [pages.yml](../.github/workflows/pages.yml) | push touching `site/` or the demo assets, manual | Publishes the landing page in [`site/`](../site) to GitHub Pages. |

To release: set `version` and `appVersion` in `deploy/helm/k9w/Chart.yaml`, date the version's section in `CHANGELOG.md`, merge to `master`, then push the tag (`git tag v0.1.0 && git push origin v0.1.0`).

The tag run publishes nothing unless the chart and CHANGELOG match the tag and CI and every e2e mode pass on the tagged commit; no manual approval is asked. After a flaky failure use "Re-run failed jobs" on the same run. A real failure, including a newly published vulnerability that `make vuln` reports, needs a fix and a new tag. `edge` moves only when the commit is still the tip of the branch, so it stays on the older image while a newer commit is being checked or has failed. Who may push a tag is a repository setting: protect `v*` with a tag ruleset (Settings → Rules).
