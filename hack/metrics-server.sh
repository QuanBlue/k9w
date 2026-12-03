#!/usr/bin/env bash
# Installs metrics-server on a kind cluster, or scales it.
#
#   hack/metrics-server.sh install   # apply the release manifest, add --kubelet-insecure-tls, wait
#   hack/metrics-server.sh down      # scale to 0: metrics.k8s.io answers 503
#   hack/metrics-server.sh up        # scale back to 1 and wait
#
# kind kubelets serve self-signed certificates, so metrics-server needs
# --kubelet-insecure-tls there. Do not use that flag on a real cluster.
set -euo pipefail

# renovate: datasource=github-releases depName=kubernetes-sigs/metrics-server
VERSION="${METRICS_SERVER_VERSION:-v0.9.1}"
URL="https://github.com/kubernetes-sigs/metrics-server/releases/download/${VERSION}/components.yaml"
K=(kubectl)

ctx="$("${K[@]}" config current-context)"
if [[ "$ctx" != kind-* && -z "${ALLOW_ANY_CLUSTER:-}" ]]; then
  echo "refusing: context $ctx is not kind-* (set ALLOW_ANY_CLUSTER=1)" >&2
  exit 1
fi

wait_ready() {
  "${K[@]}" -n kube-system rollout status deployment/metrics-server --timeout=180s
  "${K[@]}" wait --for=condition=Available apiservice/v1beta1.metrics.k8s.io --timeout=120s
}

case "${1:-install}" in
  install)
    # GitHub's release download fails now and then (CI saw a status 618): try a few times.
    for i in 1 2 3 4; do
      "${K[@]}" apply -f "$URL" && break
      [[ $i == 4 ]] && exit 1
      echo "metrics-server: download failed (try $i), retrying in $((i * 10)) s" >&2
      sleep $((i * 10))
    done
    args="$("${K[@]}" -n kube-system get deployment metrics-server -o jsonpath='{.spec.template.spec.containers[0].args}')"
    if [[ "$args" != *--kubelet-insecure-tls* ]]; then
      "${K[@]}" -n kube-system patch deployment metrics-server --type=json \
        -p '[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"}]'
    fi
    wait_ready
    ;;
  down)
    "${K[@]}" -n kube-system scale deployment/metrics-server --replicas=0
    "${K[@]}" -n kube-system wait --for=delete pod -l k8s-app=metrics-server --timeout=120s || true
    ;;
  up)
    "${K[@]}" -n kube-system scale deployment/metrics-server --replicas=1
    wait_ready
    ;;
  *)
    echo "usage: $0 install|down|up" >&2
    exit 2
    ;;
esac
