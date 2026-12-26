# Browser e2e

Playwright tests that drive the real `bin/k9w` binary in Chromium against a
kind cluster. `run.sh` runs fourteen server modes by default. Three more run on request,
`local-webkit` (in WebKit), `local-authz` (needs a second cluster) and `alertmanager` (needs Docker and Go).

| Project      | Server                                                          | Spec                  |
| ------------ | --------------------------------------------------------------- | --------------------- |
| `dev-exec`   | `serve --dev-kubeconfig --feature-exec --exec-idle-timeout=15s`  | `dev-exec.spec.mjs`   |
| `dev-noexec` | `serve --dev-kubeconfig --volume-stats --volume-stats-token-file <tmp> --volume-stats-insecure-skip-tls-verify` | `dev-noexec.spec.mjs`, `dev-diag.spec.mjs`, `dev-chunks.spec.mjs`, `dev-browse.spec.mjs` (label and fuzzy filters, logs of all pods, bookmarks; uses the `chatter` deployment of `fixtures.yaml`), `dev-filter.spec.mjs` (regex filters, CPU and memory sort (needs metrics-server), logs of all containers of the `multi` pod), `dev-nav.spec.mjs` (xray, jump to owner, CRD objects, CronJob jobs; applies `fixtures-nav.yaml`) |
| `dev-write`  | `serve --dev-kubeconfig --read-only=false --feature-secret-reveal` | `dev-write.spec.mjs`, `dev-helm.spec.mjs` |
| `local`      | `serve --kubeconfig --users-file <tmp> --feature-exec`           | `local.spec.mjs`, `local-diag.spec.mjs` |
| `local-write` | `serve --kubeconfig --users-file <tmp> --read-only=false --feature-secret-reveal` | `local-write.spec.mjs` |
| `dev-pf` | `serve --dev-kubeconfig --feature-port-forward --port-forward-origin=http://localhost:<port>` | `dev-pf.spec.mjs` |
| `local-pf` | `serve --kubeconfig --users-file <tmp> --feature-port-forward --protected-namespaces k9w-e2e-pf-locked` | `local-pf.spec.mjs` |
| `local-debug` | `serve --kubeconfig --users-file <tmp> --feature-exec` (no `--debug-images`: the spec sets the allowlist in the console, which a flag would lock) | `local-debug.spec.mjs`, `local-terminals.spec.mjs` |
| `local-passkey` | `serve --kubeconfig --users-file <tmp> --feature-exec`, at `http://localhost:$E2E_PORT` | `local-passkey.spec.mjs` |
| `local-backup` | `serve --kubeconfig --users-file <tmp>`, its own data directory (a restore replaces the whole state) | `local-backup.spec.mjs` |
| `dev-ai` | `serve --dev-kubeconfig --read-only=false --feature-ai --ai-config <tmp>` | `dev-ai.spec.mjs`, `dev-ai-diag.spec.mjs` |
| `dev-ai-readonly` | `serve --dev-kubeconfig --feature-ai --ai-config <tmp>` | `dev-ai-readonly.spec.mjs` |
| `local-ai` | `serve --kubeconfig --users-file <tmp> --read-only=false --feature-ai --ai-config <tmp>` | `local-ai.spec.mjs` |
| `local-ai-console` | as `local-ai`, without `--ai-config`: an administrator sets the assistant up in the console | `local-ai-console.spec.mjs` |
| `local-mm` | `serve --kubeconfig --users-file <tmp> --feature-ai --ai-config <tmp> --alerts-mattermost-edit-interval=1s` (with `fake-mm.mjs` and `fake-llm.mjs`) | `local-mm.spec.mjs` |
| `local-traffic` | `serve --kubeconfig --users-file <tmp> --read-only=false --metrics-config <tmp>` (with `fake-prom.mjs`, `FAKE_PROM_TRAFFIC=1`) | `local-traffic.spec.mjs` |
| `local-security` | `serve --kubeconfig --users-file <tmp> --security-schedule=off` | `local-security.spec.mjs` |
| `local-webkit` | `serve --kubeconfig --users-file <tmp>`, in **WebKit** | `local-webkit.spec.mjs` |
| `alertmanager` | `serve --kubeconfig --users-file <tmp> --alerts-listen 0.0.0.0:19094` (with `fake-hook.mjs`; Prometheus, vmalert and VictoriaMetrics in namespace `k9w-e2e-am` from `am-fixtures.mjs`; amtool, Grafana and Karma) | `local-alertmanager.spec.mjs` |
| `local-authz` | `serve --kubeconfig --users-file <tmp> --read-only=false --feature-exec --feature-port-forward --feature-ai --protected-namespaces authz-locked --install-name e2e-authz`; needs `E2E_SECOND_KUBECONFIG` | `local-authz.spec.mjs` |

`alertmanager` checks Prometheus and vmalert push and resolution, a rejected token, pull from Prometheus and from vmalert through VictoriaMetrics, and Alertmanager API v2 compatibility with amtool, Grafana and Karma. It also checks webhook routing, inhibition, namespace filtering in the browser and the API, and who may create or expire a silence. The tests run in order against one temporary k9w instance.

Use a disposable single-node kind cluster on a host with Docker host networking. The runner imports pinned images into the control-plane node, runs Grafana and Karma with Docker, and installs amtool v0.35.1 into a temporary directory with Go. The first run needs network access. The runner creates namespace `k9w-e2e-am` and two temporary containers, then removes them during cleanup. It stops if the namespace already exists. Run one copy at a time.

The receiver listens on all interfaces on port 19094 (`E2E_AM_PORT`). The pods reach it through the IPv4 gateway of the Docker `kind` network (`E2E_AM_HOST_IP` overrides it). The host also needs free loopback ports 19090 and 18428 for kubectl port forwards and 13000 and 18080 for Grafana and Karma. The webhook recorder picks a free loopback port.

`local-authz` is the authorization matrix across clusters, kubeconfigs and users. The second cluster (`E2E_SECOND_KUBECONFIG`, required) is added four times through ServiceAccounts the spec makes in `k9w-authz`: `lab` (impersonation, with its own impersonator role pinned to the user `k9w:install:e2e-authz`), `lab-ro` (shared identity, `view`), `lab-ns` (shared identity, `edit` in `team-a`, `view` in `team-b`) and `dead` (shared identity, its ServiceAccount deleted half-way). Eight accounts (`super`, `ca-lab`, `ca-labns`, `ed-a`, `vw-b`, `multi`, `none`, `pending`) get rows in the access tables; the spec computes the expected answer of every user x cluster x namespace x action from the documented rules and asks the REST API and the WebSocket (reads, Secrets, logs, can-i, writes, exec, port forwarding, nodes), then the admin API by role, a direct-API pentest (IDOR, a cluster admin's grants, reserved groups, raw `Impersonate-*` headers, CSRF and Origin), changes while users work (a downgrade, a removal, a deleted account, a revoked and a restored kubeconfig right, a revoked token, a deleted cluster, a moved server address, a restart), the assistant's refusals and the guide by role. Expected vs actual goes to `$E2E_SHOTS/authz-matrix.{md,json}`; the last test fails with the list of cells that differ. It cleans up what it made (`E2E_AUTHZ_KEEP=1` keeps it). Workloads named `authz-*` go in `team-a`, `team-b`, `staging` and `authz-locked` of the second cluster (namespaces it made are deleted) and in `k9w-e2e-authz` and `authz-locked` of the primary. It is not among the default modes (it needs the second cluster); CI runs it with a second kind cluster.

`local-webkit` covers sign-in only. WebKit does not keep the `Secure` session cookie over plain http, loopback included, so the spec checks that k9w says why. It is not among the default modes: it needs `npx playwright install webkit` (with `--with-deps`, or the system libraries it names).

`local-passkey` signs in, enrolls, steps up and manages passkeys with Chromium's virtual authenticator (CDP `WebAuthn.addVirtualAuthenticator`: CTAP2, internal, user verification). It runs at `localhost` because browsers allow no passkeys for an IP address; the other modes stay on `127.0.0.1`, where k9w says passkeys cannot be used (checked by `local`).

The cluster diagnostic of the header has a spec in three modes: `dev-diag` (the line shows a warning with CrashLoop for the `crashy` fixture, the `!` key and a click open the panel, its link opens the pod, Esc closes, narrow windows hide the line), `local-diag` (a temporary account in a group with no RBAC sees "no access" for nodes, pods and events; a temporary viewer sees the pod; both accounts are deleted afterwards) and `dev-ai-diag` ("Ask the assistant" puts the findings in the assistant's input without sending them).

The two `pf` modes apply `fixtures-pf.yaml` (namespace `k9w-e2e-pf`: a busybox pod with a small web page on port 8080 and, on port 8081, a script that echoes the request head or speaks WebSocket; and a Service). `local-pf` checks the refusals (RBAC, protected namespace, CSRF), the step-up, the sandbox of the opened page (no origin, no cookies, no k9w API), that no cookie or credential reaches the pod, a WebSocket, `:pf`, and that a link dies when stopped and at logout. `dev-pf` checks a Service forward and the separate origin.

The four `ai` modes start `fake-llm.mjs` first (see [The fake model server](#the-fake-model-server)). `dev-ai` runs the whole assistant in a browser, from the key that opens it to a confirmed write. `dev-ai-readonly` checks that on a read-only server a proposal is advice only and nothing reaches the cluster. `local-ai` checks the group rule (the viewer gets no assistant), the step-up on a confirmed proposal, that a conversation is stored encrypted and continues after a restart of the server and a plain logout, and that sign out everywhere deletes it.

The `local-debug` mode applies `fixtures-debug.yaml` (namespace `k9w-e2e-debug`: a no-shell `registry.k8s.io/pause` pod and namespace-scoped editor RBAC) and ensures `busybox:1.36` is loaded into kind. It checks flag-off hiding `D`, allowlist enforcement, `sysadmin` gating, admin node debug reading `/host/etc/os-release` with pod cleanup, editor ephemeral debug and copy-pod creation/deletion, editor node-debug refusal, and viewer refusals. `local-terminals.spec.mjs` then opens two node debug tabs (`Shift+D` and the `alt-t` picker), switches between them, types in each, uploads a file into `/tmp` and downloads it back, and closes both tabs with `alt-w`.
`local-traffic` turns the traffic map on in Admin > Clusters and reads it from service graph series that `fake-prom.mjs` serves. A viewer of every namespace and an account limited to `k9w-e2e` open the same map: the spec checks that no name of the other namespace reaches the second one, in the page or in any raw answer. It also covers the table, the graph, the edge detail, the focus map and the callers in the Delete dialog.

`local-security` applies `fixtures-security.yaml` (namespace `k9w-e2e-sec`, made anew each run): a service that asks for a login everywhere except `/uaa/actuator`, behind a Spring Cloud Gateway configuration on a NodePort. The spec turns the check on, finds the open endpoint with its public path and the Secret to rotate, reads the log of the pod to see that k9w sent only the fixed `GET` requests, closes the endpoint and sees it resolved.

`local-mm` starts `fake-mm.mjs` (a scripted Mattermost-compatible API v4 REST + WebSocket server on a free loopback port) and `fake-llm.mjs`. It configures a cluster's Mattermost-compatible channel in Admin > Clusters > Alerts, tests the connection, enables delivery and alerts, sends a Markdown test message (no HTML tags), verifies channel `@bot_k9w help` and an AI answer via `@bot_k9w`, verifies complete silence in an unconfigured channel, pairs an account via Profile > Chat apps (`pair CODE` in a DM + Confirm), verifies DM `help`, and asserts the bot token never appears in any API/page response, fake-server post, or server log.

## Run

```sh
make e2e                                   # build, then the default modes
E2E_KUBECONFIG=/path/to/kind.kubeconfig make e2e
hack/e2e/run.sh local                      # one mode, binary already built
hack/e2e/run.sh alertmanager               # real monitoring tools, binary already built
E2E_GREP='setup|permissions' hack/e2e/run.sh alertmanager  # include setup when filtering
```

`run.sh`:

1. refuses a context not named `kind-*` (the fixtures bind `k9w:admin` to
   `cluster-admin`; `E2E_ALLOW_ANY_CLUSTER=1` overrides) and refuses if the
   port is taken;
2. applies `fixtures.yaml` (idempotent) and waits for the pods: the deployments rolled
   out, `restarted` ready on its second run (it then has previous logs) and `crashy`
   crashed at least once; it stops with an error when one does not get there. A `restarted`
   pod that restarted more often (the node was restarted) is deleted first. Before each mode it
   (re)installs two Helm releases from the local chart `charts/hello` (`k9w-hello`
   with two revisions, `k9w-second`) with the `helm` CLI, which must be on the
   PATH; the Helm specs roll back and uninstall them and check the result with `helm`;
3. starts the server on `127.0.0.1:$E2E_PORT`, runs the project and stops the server it started. Modes other than `alertmanager` also print RSS before and after the project.
4. for the local modes, creates `e2e-viewer` (`k9w:viewer`) and `e2e-admin`
   (`k9w:super-admin`) and `e2e-scoped` (`k9w:viewer`, for the access-table test of `local-write`: it edits the primary cluster's table, applies the namespace bindings of the generated manifest and restores both at the end) with random `e2e-…` passwords in a temp users file, removed on
   exit;
5. before the modes, applies `fixtures-volumes.yaml` (namespace `k9w-e2e-vol`: a `local` volume and a `hostPath` volume, each bound to a claim that a running pod mounts, a third volume without a claim, and a ServiceAccount with the minimal stats role) and waits until the volumes are bound (or available) and the kubelet reports statistics for the mounted claim; `dev-noexec` runs with `--volume-stats` and a `kubectl create token` of that account, and its spec checks that the local claim shows a size and a percentage and the other two volumes `n/a`;
6. fails a mode whose server output (logs and audit lines) contains any of
   the fake Secret values or YAML markers the specs use, or the volume statistics token.

`dev-write` and `local-write` also cover the node, rollout, image and CronJob actions, on the workloads of namespace `k9w-e2e-ops` (they run no pods). They cordon the node of the test cluster and uncordon it again, also when a test fails, and they never drain it: only a dry run, and a drain that the fixture pods without a controller are sure to block.

Env: `E2E_KUBECONFIG` (default `$KUBECONFIG`, then `~/.kube/config`), `E2E_SECOND_KUBECONFIG` (optional: a second kind cluster for the multi-cluster flow of the local mode, since the primary cluster cannot be added under an alias, and the cluster the k9w cluster admin test of `local` gives to its cluster admin (the primary one without it); without it only the refusal is checked),
`E2E_PORT` (8080), `E2E_BIN` (`bin/k9w`), `E2E_SHOTS` (screenshot directory,
`/tmp`; files are `i-k9w-<name>.png`, and `x-k9w-<name>.png` for the write
actions), `E2E_PATH` (serve under a base path,
e.g. `E2E_PATH=/a/k9w`: the external URL becomes `http://127.0.0.1:$E2E_PORT/a/k9w`
and every spec runs under it; default the root). `run.sh` exports
`E2E_SERVER_LOG` (the mode's server output) for the audit checks, and `E2E_RESTART`
(`restart.sh`: a graceful stop and a new process with the same flags and data; `restartServer()`
in `lib.mjs`). Failure traces go to
`hack/e2e/test-results/<mode>/` (git-ignored).

## The fake model server

`fake-llm.mjs` stands in for a model provider in the `ai` modes. It speaks the OpenAI-compatible streaming API (`POST /v1/chat/completions`, server-sent events, `tool_calls` deltas, a usage chunk, `[DONE]`), has no dependencies and listens on `127.0.0.1` only. It is scripted, not smart: the last user message holds a keyword such as `[scenario:diagnose]` or `[scenario:scale:3]`, and the number of assistant messages after it says which step of the script comes next. `run.sh` starts it on a free port, writes an `--ai-config` that points a provider `fake` (models `fake-small` and `fake-large`, no key) at it, and stops it after the mode. Specs read what it received through `GET /_requests` and reset it with `POST /_reset`. No test calls a real provider.

`fake-prom.mjs` stands in for a Prometheus, the metrics source of the assistant. `run.sh` starts it with the model server (the four `ai` modes), puts it in the `--ai-config` as `metrics.prometheus.url` and sets `E2E_FAKE_PROM`. It serves `GET /api/v1/status/buildinfo`, `/api/v1/query` and `/api/v1/query_range` (three series of 60 points for any query), listens on `127.0.0.1` only, and records every request: the specs read them with `GET /_requests` and reset them with `POST /_reset`. The scenario `[scenario:metrics]` (or `[scenario:metrics:NAMESPACE]`) of `fake-llm.mjs` makes the model call `query_metrics` with the template `pod_cpu`. `dev-ai` asserts the tool line and that the PromQL received is limited to the namespace; `local-ai` asserts that the admin console tests the connection (and that a refused address says so), and that an editor without Kubernetes rights is refused and no query reaches the Prometheus.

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

Without sudo, fetch the few missing libraries into your home directory and point the
loader at them (Ubuntu 24.04; `ldd` on the Chromium binary shows which ones are missing):

```sh
d=~/.cache/k9w-e2e-libs; mkdir -p "$d/debs" "$d/root"; cd "$d/debs"
apt-get download libnspr4 libnss3 libasound2t64      # downloading needs no root
for f in *.deb; do dpkg -x "$f" "$d/root"; done      # unpacks into $d/root, nothing is installed
export LD_LIBRARY_PATH=~/.cache/k9w-e2e-libs/root/usr/lib/x86_64-linux-gnu
hack/e2e/run.sh dev-ai
```

`LD_LIBRARY_PATH` must be set in the environment of `run.sh` (Playwright's Chromium
inherits it). Nothing outside `~/.cache/k9w-e2e-libs` is touched.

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

Namespaces `k9w-e2e`, `k9w-e2e-vol`, `k9w-e2e-pf` and `k9w-e2e-debug` with their objects, the `crontabs.stable.example.com` and
`widgets.stable.example.com` CRDs,
ClusterRole `k9w-e2e-node-reader` and ClusterRoleBindings `k9w-e2e-viewer`,
`k9w-e2e-viewer-nodes`, `k9w-e2e-admin`. Remove them with
`kubectl delete -f hack/e2e/fixtures.yaml -f hack/e2e/fixtures-volumes.yaml -f hack/e2e/fixtures-pf.yaml -f hack/e2e/fixtures-debug.yaml`.

## CI

`.github/workflows/e2e.yml` runs the suite on pushes to the default branch, nightly and on
demand (not on pull requests): one job per mode, each with its own kind cluster (kind and
node image pinned), metrics-server, `make build`, `npx playwright install --with-deps
chromium` and `run.sh <mode>`. A failed mode runs once more from the start, with a warning on
the run, and passes if that try passes. Either way `test-results/` (the first try in
`first-try/`) is uploaded as the artifact `e2e-<mode>`: Playwright's traces and screenshots, and the server's output (`server.log`,
which `run.sh` copies there for a failed or interrupted mode, with the fake servers' logs in
the AI modes). The job log of a failed job also lists the cluster's pods, volumes and last events.
No second cluster is set up, so of the multi-cluster flow only the refusal is checked.

A new cluster is faster and emptier than a long-used one, which is where specs break: they
must not rely on objects that `run.sh` does not create, nor press a key before the view it is
meant for is on the screen (most views are chunks loaded on first use). To try it locally:
`kind create cluster --name k9w-repro --kubeconfig /tmp/k9w-repro.kubeconfig`, then run with
`E2E_KUBECONFIG` set to that file, and delete the cluster afterwards.
