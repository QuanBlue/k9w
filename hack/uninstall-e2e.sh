#!/usr/bin/env bash
# Checks that `helm uninstall` leaves no k9w data behind (and that upgrades,
# rollbacks and uninstall.keepData delete nothing), on a kind cluster.
#
#   hack/uninstall-e2e.sh
#
# Env:
#   E2E_CLUSTER     kind cluster name (k9w-helm); it must exist
#   E2E_KUBECONFIG  kubeconfig written for that cluster (/tmp/k9w-uninstall.kubeconfig)
#   E2E_IMAGE       image to load (k9w:uninstall-e2e; built with `make image` if missing)
#   E2E_NAMESPACE   namespace to create and delete (k9w-uninstall-e2e); it must not exist
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cluster="${E2E_CLUSTER:-k9w-helm}"
export KUBECONFIG="${E2E_KUBECONFIG:-/tmp/k9w-uninstall.kubeconfig}"
image="${E2E_IMAGE:-k9w:uninstall-e2e}"
ns="${E2E_NAMESPACE:-k9w-uninstall-e2e}"
rel=unin
full="$rel-k9w"
chart="$root/deploy/helm/k9w"

for t in kind kubectl helm docker; do
  command -v "$t" >/dev/null || { echo "error: $t not found" >&2; exit 1; }
done

work="$(mktemp -d)"
created=0
failed=0
cleanup() {
  if [ "$created" = 1 ]; then
    helm uninstall "$rel" -n "$ns" --no-hooks >/dev/null 2>&1 || true
    kubectl delete namespace "$ns" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT
pass() { echo "PASS  $1"; }
fail() {
  echo "FAIL  $1" >&2
  failed=1
}
check() { # name, command...
  local name="$1"
  shift
  if "$@"; then pass "$name"; else fail "$name"; fi
}
k() { kubectl "$@"; }

kind export kubeconfig --name "$cluster" --kubeconfig "$KUBECONFIG" >/dev/null
[ "$(k config current-context)" = "kind-$cluster" ] || { echo "error: unexpected context" >&2; exit 1; }
if k get namespace "$ns" >/dev/null 2>&1; then
  echo "error: namespace $ns exists; delete it or set E2E_NAMESPACE" >&2
  exit 1
fi
docker image inspect "$image" >/dev/null 2>&1 || make -C "$root" image IMAGE="$image"
kind load docker-image "$image" --name "$cluster" >/dev/null

api_cidrs="$(k get endpointslices -n default -l kubernetes.io/service-name=kubernetes \
  -o jsonpath='{range .items[*].endpoints[*]}{.addresses[0]}/32{","}{end}' | sed 's/,$//')"

values=(--set externalURL=https://k9w.example.com
  --set image.repository="${image%:*}" --set image.tag="${image##*:}"
  --set persistence.enabled=true --set audit.persistence.enabled=true
  --set ai.enabled=true --set volumeStats.enabled=true
  --set "networkPolicy.apiServer.cidrs={$api_cidrs}")

install() { # extra helm args...
  helm install "$rel" "$chart" -n "$ns" --create-namespace --wait --timeout 3m "${values[@]}" "$@" >/dev/null
}

state_secrets=(k9w-users k9w-keys k9w-ai k9w-clusters k9w-logins k9w-activity k9w-stats k9w-user-stats
  k9w-ai-usage k9w-portforwards k9w-challenges k9w-prefs k9w-rightsizing k9w-alerts k9w-alertmanager k9w-settings k9w-security k9w-security-images)
for i in $(seq 0 15); do state_secrets+=("k9w-conv-$i"); done
for i in $(seq 0 7); do state_secrets+=("k9w-history-$i"); done
for i in $(seq 0 7); do state_secrets+=("k9w-events-$i"); done

has_data() { # secret
  [ -n "$(k -n "$ns" get secret "$1" -o jsonpath='{.data}' 2>/dev/null)" ]
}
has_user() { k -n "$ns" get secret k9w-users -o jsonpath='{.data}' 2>/dev/null | grep -q '"un-admin"'; }
all_state() { k -n "$ns" get secret "${state_secrets[@]}" >/dev/null 2>&1; }
claims() { k -n "$ns" get pvc "$full-data" "$full-audit" >/dev/null 2>&1; }

# Every object of the cluster (events aside) that is in the namespace or carries
# the name or the instance label of the release.
resources="$(k api-resources --verbs=list -o name | grep -v '^events' | paste -sd,)"
leftovers() {
  k get "$resources" -A --ignore-not-found \
    -o custom-columns=KIND:.kind,NS:.metadata.namespace,NAME:.metadata.name,LABELS:.metadata.labels,CLAIM:.spec.claimRef.namespace 2>/dev/null |
    awk -v ns="$ns" -v rel="$rel" '
      NR == 1 { next }
      # What every namespace has, and the namespace itself (helm never removes it).
      $2 == ns && ($1 == "ConfigMap" && $3 == "kube-root-ca.crt" || $1 == "ServiceAccount" && $3 == "default") { next }
      $1 == "Namespace" && $3 == ns { next }
      $1 == "PodMetrics" { next }
      $2 == ns || index($3, ns) || index($3, rel "-k9w") || index($0, "instance:" rel "]") || index($0, "instance:" rel " ") || $NF == ns { print $1, $2, $3 }'
}
wait_gone() {
  local left=""
  for _ in $(seq 60); do
    left="$(leftovers)"
    [ -z "$left" ] && return 0
    sleep 3
  done
  echo "$left" | sed 's/^/      left: /' >&2
  return 1
}

echo "== install $rel in $ns"
created=1
install
check "no cleanup Job at install" sh -c "! kubectl -n $ns get job $full-cleanup >/dev/null 2>&1"

echo "== data"
pw="e2e-$(head -c 24 /dev/urandom | base64 | tr -d '/+=')"
printf '%s\n' "$pw" | k -n "$ns" exec -i "deploy/$full" -- k9w user add un-admin --group k9w:super-admin --password >/dev/null 2>&1
check "an account was created" has_user
printf '%s' '[{"subject":"group","name":"k9w:viewer","role":"viewer","namespaces":["default"]}]' |
  k -n "$ns" exec -i "deploy/$full" -- k9w cluster access default --set - >/dev/null 2>&1 &&
  pass "an access table was saved (settings change)" || fail "cluster access --set"
check "k9w-clusters holds data" has_data k9w-clusters
# A conversation needs a model provider: stand in for one by writing a shard.
k -n "$ns" patch secret k9w-conv-3 --type=merge -p '{"data":{"e2e":"c2VhbGVk"}}' >/dev/null
check "k9w-keys holds data" has_data k9w-keys
printf '%s\n' 'uninstall-e2e passphrase 0123456789' |
  k -n "$ns" exec -i "deploy/$full" -- k9w backup --out - --passphrase-file - >"$work/backup.k9wb" 2>/dev/null &&
  [ -s "$work/backup.k9wb" ] && pass "a backup was made (it lives outside the cluster)" || fail "k9w backup"
check "all 26 state Secrets exist" all_state
check "both volume claims exist" claims

echo "== upgrade and rollback delete nothing"
# No --force here: Helm cannot replace a bound claim (hack/kind-install-e2e.sh forces).
helm upgrade "$rel" "$chart" -n "$ns" --reuse-values --set logLevel=debug --wait --timeout 3m >/dev/null &&
  helm rollback "$rel" 1 -n "$ns" --wait --timeout 3m >/dev/null &&
  pass "upgrade and rollback" || fail "upgrade/rollback"
check "after them: state, account and claims are there" sh -c "kubectl -n $ns get secret k9w-conv-3 >/dev/null && kubectl -n $ns get pvc $full-data $full-audit >/dev/null"
check "after them: the account is there" has_user

echo "== uninstall with uninstall.keepData=true"
helm upgrade "$rel" "$chart" -n "$ns" --reuse-values --set uninstall.keepData=true --wait --timeout 3m >/dev/null
helm uninstall "$rel" -n "$ns" --wait --timeout 3m >"$work/keep.log" 2>&1 && pass "helm uninstall with keepData" || {
  fail "helm uninstall with keepData"
  cat "$work/keep.log" >&2
  helm uninstall "$rel" -n "$ns" --debug --timeout 3m >&2 || true
}
check "keepData: every state Secret kept" all_state
check "keepData: the account kept" has_user
check "keepData: both claims kept" claims

echo "== reinstall over the kept data, then uninstall (default: delete)"
install
check "the reinstall uses the kept account" has_user
if helm uninstall "$rel" -n "$ns" --wait --timeout 5m >"$work/uninstall.log" 2>&1; then
  pass "helm uninstall"
else
  fail "helm uninstall"
  cat "$work/uninstall.log" >&2
  k -n "$ns" logs "job/$full-cleanup" >&2 || true
  k -n "$ns" describe job "$full-cleanup" >&2 || true
fi
check "no k9w object left in any namespace or cluster scope (the cleanup Job and its RBAC included)" wait_gone

echo "== a fresh install and uninstall"
install
helm uninstall "$rel" -n "$ns" --wait --timeout 5m >/dev/null && pass "helm uninstall of a fresh install" || fail "helm uninstall (fresh)"
check "fresh install: nothing left" wait_gone

if [ "$failed" = 0 ]; then
  echo "uninstall-e2e: all checks passed"
else
  echo "uninstall-e2e: FAILED"
  exit 1
fi
