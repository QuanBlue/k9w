#!/usr/bin/env bash
# Integration test of the state replicas share (docs/security.md, "Replicas"):
# two of each service (sign-in and passkeys, statistics, the assistant's token
# budget, port forward records) on the Secrets of a real API server, with only
# the namespaced Role the chart renders for them. It needs go, helm, kubectl and
# a test cluster; it makes a namespace of its own and deletes it again.
#
#   E2E_KUBECONFIG=/path/to/kubeconfig hack/replicas-it.sh
set -euo pipefail
cd "$(dirname "$0")/.."

: "${E2E_KUBECONFIG:?set E2E_KUBECONFIG to the kubeconfig of a test cluster}"
export KUBECONFIG="$E2E_KUBECONFIG"
ns="k9w-replicas-it-$$"
tmp="$(mktemp -d)"
created=
cleanup() {
  [ -z "$created" ] || kubectl delete namespace "$ns" --wait=false >/dev/null
  rm -rf "$tmp"
}
trap cleanup EXIT

# Fails if the namespace exists, so that only ours is ever deleted.
kubectl create namespace "$ns" >/dev/null
created=1

# The chart's Secrets, ServiceAccount, Role and RoleBinding. The ClusterRole
# (impersonation) is not needed here and is left out.
helm template k9w deploy/helm/k9w -n "$ns" --set externalURL=https://k9w.example.com --set replicaCount=2 \
  --show-only templates/secrets.yaml --show-only templates/rbac.yaml |
  awk 'function flush() { if (doc != "" && !cluster) printf "---\n%s", doc; doc = ""; cluster = 0 }
       /^---/ { flush(); next }
       /^kind: Cluster/ { cluster = 1 }
       { doc = doc $0 "\n" }
       END { flush() }' >"$tmp/objects.yaml"
kubectl apply -n "$ns" -f "$tmp/objects.yaml" >/dev/null

kubectl config view --raw --minify -o jsonpath='{.clusters[0].cluster.certificate-authority-data}' | base64 -d >"$tmp/ca.crt"
K9W_IT_HOST="$(kubectl config view --raw --minify -o jsonpath='{.clusters[0].cluster.server}')"
K9W_IT_TOKEN="$(kubectl create token k9w -n "$ns" --duration=15m)"
export K9W_IT_HOST K9W_IT_TOKEN K9W_IT_CA="$tmp/ca.crt" K9W_IT_NS="$ns"

# One package at a time: some write the same Secrets.
go test -p 1 -count=1 -tags integration -run Integration -v ./internal/store/ ./internal/auth/ \
  ./internal/stats/ ./internal/ai/ ./internal/portforward/
