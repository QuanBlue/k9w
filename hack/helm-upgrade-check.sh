#!/usr/bin/env bash
# Checks that `helm install` followed by two `helm upgrade`s (no-op and changed
# values) succeeds against a live Kubernetes cluster (kind). Catches server-side
# apply conflicts such as an aggregated ClusterRole whose `.rules` field is
# owned by clusterrole-aggregation-controller (Helm 4).
#
#   hack/helm-upgrade-check.sh
#
# Env:
#   CHART              chart path (default: deploy/helm/k9w)
#   HELM               helm binary to run (default: helm)
#   NAMESPACE          namespace to create and remove (default: k9w-upgrade-check)
#   RELEASE            Helm release name (default: k9w)
#   ALLOW_ANY_CLUSTER  set to 1 to allow a non-kind kubeconfig context
#   KEEP               set to 1 to leave the release and namespace after the run
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
chart="${CHART:-$root/deploy/helm/k9w}"
helm_bin="${HELM:-helm}"
ns="${NAMESPACE:-k9w-upgrade-check}"
rel="${RELEASE:-k9w}"

command -v kubectl >/dev/null || { echo "error: kubectl not found" >&2; exit 1; }
command -v "$helm_bin" >/dev/null || { echo "error: $helm_bin not found" >&2; exit 1; }

ctx="$(kubectl config current-context)"
if [[ "$ctx" != kind-* && "${ALLOW_ANY_CLUSTER:-}" != 1 ]]; then
  echo "error: current context '$ctx' is not a kind cluster; set ALLOW_ANY_CLUSTER=1 to override" >&2
  exit 1
fi

if kubectl get namespace "$ns" >/dev/null 2>&1; then
  echo "error: namespace $ns already exists; delete it or set NAMESPACE" >&2
  exit 1
fi

created=0
cleanup() {
  if [[ "$created" = 1 && "${KEEP:-}" != 1 ]]; then
    "$helm_bin" uninstall "$rel" -n "$ns" --no-hooks >/dev/null 2>&1 || true
    if [[ "${CI:-}" = true ]]; then
      kubectl delete namespace "$ns" --ignore-not-found --wait=false >/dev/null 2>&1 || true
    else
      kubectl delete namespace "$ns" --ignore-not-found --wait=true --timeout=60s >/dev/null 2>&1 || true
    fi
  fi
}
trap cleanup EXIT

helm_ver="$("$helm_bin" version --short)"
echo "== helm upgrade check ($helm_ver, context=$ctx, ns=$ns, chart=$chart)"

# Enable all RBAC and ClusterRole templates so every cluster-scoped manifest is
# exercised on install and upgrade. No --wait: this checks manifest apply and
# upgrade, not image pull or pod readiness.
values=(
  --set externalURL=https://k9w.example.com
  --set image.tag=edge
  --set rbac.createDefaultBindings=true
  --set rbac.nodeHealth=true
  --set rbac.viewNodes=true
  --set 'rbac.namespaces={default}'
  --set rbac.editorSecrets=namespaces
  --set alerts.enabled=true
  --set alerts.certificateExpiry=true
  --set history.enabled=true
  --set pulses.history=true
  --set rightsizing.enabled=true
  --set features.exec=true
  --set features.debug=true
  --set debug.sweeper.enabled=true
  --set volumeStats.enabled=true
  --set security.enabled=true
  --set security.probe.enabled=false
)

echo "== helm install"
created=1
"$helm_bin" install "$rel" "$chart" -n "$ns" --create-namespace "${values[@]}"

echo "== wait for clusterrole-aggregation-controller to populate the view ClusterRole"
view_role="$(kubectl get clusterrole \
  -l "app.kubernetes.io/instance=$rel,app.kubernetes.io/name=k9w" \
  -o jsonpath='{range .items[?(@.aggregationRule)]}{.metadata.name}{"\n"}{end}' | head -n 1)"
if [[ -z "$view_role" ]]; then
  echo "error: aggregated ClusterRole not found for release $rel" >&2
  exit 1
fi

filled=0
for _ in $(seq 30); do
  if [[ -n "$(kubectl get clusterrole "$view_role" -o jsonpath='{.rules[0].verbs[0]}' 2>/dev/null)" ]]; then
    filled=1
    break
  fi
  sleep 1
done
if [[ "$filled" != 1 ]]; then
  echo "error: clusterrole-aggregation-controller did not populate rules on $view_role within 30s" >&2
  kubectl get clusterrole "$view_role" -o yaml >&2 || true
  exit 1
fi
echo "ok    aggregated ClusterRole $view_role populated"

echo "== helm upgrade (no change)"
"$helm_bin" upgrade "$rel" "$chart" -n "$ns" "${values[@]}"

echo "== helm upgrade (changed values)"
"$helm_bin" upgrade "$rel" "$chart" -n "$ns" "${values[@]}" \
  --set replicaCount=2 \
  --set-string 'podAnnotations.k9w\.io/upgrade-check=upgraded'

replicas="$(kubectl -n "$ns" get deployment -l "app.kubernetes.io/instance=$rel,app.kubernetes.io/name=k9w" -o jsonpath='{.items[0].spec.replicas}')"
if [[ "$replicas" != 2 ]]; then
  echo "error: expected deployment spec.replicas=2 after upgrade, got '$replicas'" >&2
  exit 1
fi

echo "PASS  helm install and upgrade ($helm_ver)"
