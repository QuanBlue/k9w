#!/usr/bin/env bash
# Installs or removes a small VictoriaMetrics (single node) on a kind cluster, scraping the
# kubelets and cAdvisor: the metrics source for the k9w right-sizing report.
#
#   hack/metrics/vm.sh install     # apply hack/metrics/victoria-metrics.yaml, wait for it
#   hack/metrics/vm.sh uninstall   # delete the namespace and the cluster-scoped objects
#
# Lab use only: it turns TLS verification off towards the kubelets (kind kubelets serve
# self-signed certificates).
set -euo pipefail

# renovate: datasource=docker depName=victoriametrics/victoria-metrics
VERSION="${VM_VERSION:-v1.131.0}"
DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
K=(kubectl)

ctx="$("${K[@]}" config current-context)"
if [[ "$ctx" != kind-* && -z "${ALLOW_ANY_CLUSTER:-}" ]]; then
  echo "refusing: context $ctx is not kind-* (set ALLOW_ANY_CLUSTER=1)" >&2
  exit 1
fi

case "${1:-install}" in
  install)
    sed "s#__VM_VERSION__#${VERSION}#" "$DIR/victoria-metrics.yaml" | "${K[@]}" apply -f -
    "${K[@]}" -n k9w-metrics rollout status deployment/victoria-metrics --timeout=240s
    echo "metrics source for k9w: http://victoria-metrics.k9w-metrics.svc:8428"
    ;;
  uninstall)
    "${K[@]}" delete namespace k9w-metrics --ignore-not-found
    "${K[@]}" delete clusterrolebinding/k9w-metrics-vm clusterrole/k9w-metrics-vm --ignore-not-found
    ;;
  *)
    echo "usage: $0 install|uninstall" >&2
    exit 2
    ;;
esac
