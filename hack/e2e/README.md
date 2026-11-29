# Browser e2e

Playwright tests that drive the real `bin/k9w` binary in Chromium against a
kind cluster, in five server modes:

| Project      | Server                                                          | Spec                  |
| ------------ | --------------------------------------------------------------- | --------------------- |
| `dev-exec`   | `serve --dev-kubeconfig --feature-exec --exec-idle-timeout=15s`  | `dev-exec.spec.mjs`   |
| `dev-noexec` | `serve --dev-kubeconfig`                                         | `dev-noexec.spec.mjs` |
| `dev-write`  | `serve --dev-kubeconfig --read-only=false --feature-secret-reveal` | `dev-write.spec.mjs`, `dev-helm.spec.mjs` |
| `local`      | `serve --kubeconfig --users-file <tmp> --feature-exec`           | `local.spec.mjs`      |
| `local-write` | `serve --kubeconfig --users-file <tmp> --read-only=false --feature-secret-reveal` | `local-write.spec.mjs` |

## Run

```sh
make e2e                                   # build, then all five modes
E2E_KUBECONFIG=/path/to/kind.kubeconfig make e2e
hack/e2e/run.sh local                      # one mode, binary already built
```

`run.sh`:

1. refuses a context not named `kind-*` (the fixtures bind `k9w:admin` to
   `cluster-admin`; `E2E_ALLOW_ANY_CLUSTER=1` overrides) and refuses if the
   port is taken;
2. applies `fixtures.yaml` (idempotent) and waits for the pods; before each mode it
   (re)installs two Helm releases from the local chart `charts/hello` (`k9w-hello`
   with two revisions, `k9w-second`) with the `helm` CLI, which must be on the
   PATH; the Helm specs roll back and uninstall them and check the result with `helm`;
3. for each mode starts the server on `127.0.0.1:$E2E_PORT`, prints its RSS
   idle and after the run, runs the project and stops the server it started;
4. for `local` and `local-write`, creates `e2e-viewer` (`k9w:viewer`) and `e2e-admin`
   (`k9w:admin`) with random `e2e-…` passwords in a temp users file, removed on
   exit;
5. fails a mode whose server output (logs and audit lines) contains any of
   the fake Secret values or YAML markers the specs use.

Env: `E2E_KUBECONFIG` (default `$KUBECONFIG`, then `~/.kube/config`),
`E2E_PORT` (8080), `E2E_BIN` (`bin/k9w`), `E2E_SHOTS` (screenshot directory,
`/tmp`; files are `i-k9w-<name>.png`, and `x-k9w-<name>.png` for the write
actions), `E2E_PATH` (serve under a base path,
e.g. `E2E_PATH=/a/k9w`: the external URL becomes `http://127.0.0.1:$E2E_PORT/a/k9w`
and every spec runs under it; default the root). `run.sh` exports
`E2E_SERVER_LOG` (the mode's server output) for the audit checks. Failure traces go to
`hack/e2e/test-results/<mode>/` (git-ignored).

The `local` project takes about 3.5 minutes: it waits the real 60 s keep-alive
interval and the server's 60 s WebSocket session re-check, since neither has a
flag to shorten it.

## Requirements

- a kind cluster and `kubectl`; images `busybox:1.36` and
  `registry.k8s.io/pause:3.10.1` pullable (or loaded with `kind load`);
- Node 22 (`npm ci` runs here on first use);
- Chromium for Playwright: `npx playwright install chromium`, plus
  `npx playwright install-deps chromium` (needs sudo, as Playwright documents)
  on hosts missing the system libraries.

## metrics-server

The usage columns and the header figures (`docs/api.md`, appendix C) read
`metrics.k8s.io`. kind has no metrics-server; install it once with:

```sh
hack/metrics-server.sh install   # release v0.9.1 manifest + --kubelet-insecure-tls
```

which runs:

```sh
kubectl apply -f https://github.com/kubernetes-sigs/metrics-server/releases/download/v0.9.1/components.yaml
kubectl -n kube-system patch deployment metrics-server --type=json \
  -p '[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"}]'
kubectl -n kube-system rollout status deployment/metrics-server
kubectl wait --for=condition=Available apiservice/v1beta1.metrics.k8s.io
```

`--kubelet-insecure-tls` is needed because kind kubelets serve self-signed
certificates; never use it on a real cluster. The first figures appear about
15 to 30 s after the pod starts (`kubectl top nodes` answers then).
`METRICS_SERVER_VERSION` overrides the version.

To test the path without metrics: `hack/metrics-server.sh down` (scale to 0;
`metrics.k8s.io` answers 503, usage cells show `n/a`, `stats` sends `null`),
then `hack/metrics-server.sh up`. The script refuses a context not named
`kind-*` unless `ALLOW_ANY_CLUSTER=1`.

## Left on the cluster

Namespace `k9w-e2e` with its objects, the `crontabs.stable.example.com` and
`widgets.stable.example.com` CRDs,
ClusterRole `k9w-e2e-node-reader` and ClusterRoleBindings `k9w-e2e-viewer`,
`k9w-e2e-viewer-nodes`, `k9w-e2e-admin`. Remove them with
`kubectl delete -f hack/e2e/fixtures.yaml`.

## CI

Not wired into CI. A job would need: a kind cluster (e.g.
`helm/kind-action`), the two images, `npx playwright install --with-deps
chromium`, `make e2e`, about 6 minutes, and the `test-results/` directory
uploaded as an artifact on failure.
