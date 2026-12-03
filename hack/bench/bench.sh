#!/usr/bin/env bash
# Large-cluster benchmark: a fake cluster (kwok), the real k9w binary and
# simulated viewers. Method and results: docs/benchmark.md.
#
#   hack/bench/bench.sh [small] [medium] [large]     (default: small medium)
#
# Env: BENCH_PORT (9106), BENCH_VIEWERS (1,10,50), BENCH_DURATION (60s),
#      BENCH_BROWSER (large: presets that also get a browser run; "" for none),
#      BENCH_BIN (bin/k9w), BENCH_OUT (hack/bench/results/<date>-<commit>.json),
#      BENCH_KEEP=1 keeps the cluster, BENCH_GOMEMLIMIT sets GOMEMLIMIT of k9w,
#      BENCH_MAX_LOAD (half the cores): wait up to 10 min before each measurement
#      until the load average is below this; 0 does not wait.
#
# The script creates the kwok cluster "k9w-bench" (deleting an older one of that
# name) with a kubeconfig of its own in a temporary directory, so your
# kubeconfig and its current context are not touched.
set -euo pipefail
# The fake cluster is made of Go programs that inherit this environment: a
# memory limit meant for k9w would starve them.
unset GOMEMLIMIT

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "$here/../.." && pwd)"
# renovate: datasource=go depName=sigs.k8s.io/kwok
KWOK_VERSION=v0.8.0
name=k9w-bench
port="${BENCH_PORT:-9106}"
bin="${BENCH_BIN:-$root/bin/k9w}"
browser_presets="${BENCH_BROWSER-large}"
presets=("$@")
[ ${#presets[@]} -gt 0 ] || presets=(small medium)

[ -x "$bin" ] || { echo "error: $bin not found; run make build" >&2; exit 1; }
command -v go >/dev/null || { echo "error: go not found" >&2; exit 1; }
PATH="$PATH:$(go env GOPATH)/bin"
for tool in kwok kwokctl; do
  if ! command -v "$tool" >/dev/null || [[ "$("$tool" --version)" != *"version $KWOK_VERSION "* ]]; then
    echo "== installing $tool $KWOK_VERSION"
    # Outside the module: the benchmark adds nothing to go.mod.
    (cd /tmp && go install "sigs.k8s.io/kwok/cmd/$tool@$KWOK_VERSION")
  fi
done
kwok_dir="$(cd /tmp && go mod download -json "sigs.k8s.io/kwok@$KWOK_VERSION" | sed -n 's/^\t"Dir": "\(.*\)",$/\1/p')"
metrics="$kwok_dir/kustomize/metrics/resource/metrics-resource.yaml"
[ -f "$metrics" ] || { echo "error: $metrics not found" >&2; exit 1; }

browser=""
if [ -n "$browser_presets" ]; then
  for p in "${presets[@]}"; do
    [[ ",$browser_presets," == *",$p,"* ]] && browser="$here/scroll.mjs"
  done
fi
if [ -n "$browser" ]; then
  command -v node >/dev/null || { echo "error: node not found (BENCH_BROWSER= skips the browser run)" >&2; exit 1; }
  [ -d "$root/hack/e2e/node_modules" ] || (cd "$root/hack/e2e" && npm ci --no-audit --no-fund)
  (cd "$root/hack/e2e" && ./node_modules/.bin/playwright install chromium-headless-shell)
fi

work="$(mktemp -d /tmp/k9w-bench.XXXXXX)"
kubeconfig="$work/kubeconfig"
created=""
cleanup() {
  if [ -n "$created" ] && [ "${BENCH_KEEP:-}" != 1 ]; then
    echo "== deleting the cluster"
    kwokctl delete cluster --name "$name" --kubeconfig "$kubeconfig" >/dev/null 2>&1 ||
      echo "warning: delete it with: kwokctl delete cluster --name $name" >&2
  fi
  if [ "${BENCH_KEEP:-}" = 1 ]; then
    echo "kept: cluster $name, kubeconfig $kubeconfig"
  else
    rm -rf "$work"
  fi
}
trap cleanup EXIT

if kwokctl get clusters 2>/dev/null | grep -qx "$name"; then
  echo "== deleting the old cluster $name"
  kwokctl delete cluster --name "$name" --kubeconfig "$kubeconfig" >/dev/null
fi

echo "== creating the cluster (the first run downloads the Kubernetes binaries)"
created=1
kwokctl create cluster --name "$name" --runtime binary --kubeconfig "$kubeconfig" \
  --disable kube-scheduler --disable-qps-limits --enable metrics-server \
  --kube-audit-policy "$here/audit-policy.yaml" \
  --config "$here/kwok.yaml" --config "$metrics" \
  --wait 180s >"$work/kwokctl.log" 2>&1 || { tail -n 20 "$work/kwokctl.log" >&2; exit 1; }
audit="${KWOK_WORKDIR:-$HOME/.kwok}/clusters/$name/logs/audit.log"
[ -f "$audit" ] || { echo "error: audit log $audit not found" >&2; exit 1; }

commit="$(git -C "$root" rev-parse --short=12 HEAD)"
git -C "$root" diff --quiet HEAD -- cmd internal web/src || commit="$commit-dirty"
out="${BENCH_OUT:-$here/results/$(date -u +%F)-$commit.json}"

(cd "$root" && go build -o "$work/driver" ./hack/bench/driver)
logs="$work/logs"
mkdir -p "$logs"
"$work/driver" -kubeconfig "$kubeconfig" -audit "$audit" -k9w "$bin" -port "$port" \
  -presets "$(IFS=,; echo "${presets[*]}")" -viewers "${BENCH_VIEWERS:-1,10,50}" \
  -duration "${BENCH_DURATION:-60s}" -browser "$browser" -browser-presets "$browser_presets" \
  -max-load "${BENCH_MAX_LOAD:-$(($(nproc) / 2))}" \
  -commit "$commit" -logs "$logs" -out "$out" -k9w-gomemlimit "${BENCH_GOMEMLIMIT:-}"
