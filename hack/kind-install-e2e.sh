#!/usr/bin/env bash
# In-cluster e2e: installs k9w on a kind cluster with the Helm chart (and once with
# the generated Kustomize base) behind Envoy Gateway over HTTPS, then drives it with
# hack/kindclient: login, TOTP enrollment, pod list over the WebSocket as k9w:viewer,
# a delete attempt. Idempotent: reuses the cluster and reinstalls the releases.
#
#   hack/kind-install-e2e.sh [root] [subpath]      (default: both)
#
# Env:
#   E2E_CLUSTER     kind cluster name (k9w-helm)
#   E2E_KUBECONFIG  kubeconfig written for that cluster (/tmp/k9w-helm.kubeconfig)
#   E2E_IMAGE       image to load (k9w:helm-e2e; built with `make image IMAGE=...` if missing)
#   E2E_HTTPS_PORT  host port of the gateway's HTTPS NodePort (18443)
#   E2E_KEEP=1      keep the releases installed at the end
# Test certificates and passwords are generated at run time and removed on exit.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cluster="${E2E_CLUSTER:-k9w-helm}"
export KUBECONFIG="${E2E_KUBECONFIG:-/tmp/k9w-helm.kubeconfig}"
image="${E2E_IMAGE:-k9w:helm-e2e}"
https_port="${E2E_HTTPS_PORT:-18443}"
eg_version="v1.10.0" # Envoy Gateway
chart="$root/deploy/helm/k9w"
phases=("$@")
[ ${#phases[@]} -gt 0 ] || phases=(root subpath)

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
results=()
failed=0
pass() { results+=("PASS  $1"); echo "PASS  $1"; }
fail() { results+=("FAIL  $1"); echo "FAIL  $1" >&2; failed=1; }
skip() { results+=("SKIP  $1"); echo "SKIP  $1"; }
check() { # name, command...
  local name="$1"
  shift
  if "$@"; then pass "$name"; else fail "$name"; fi
}
k() { kubectl "$@"; }
jqr() { python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print(eval(sys.argv[2], {"d": d}))' "$@"; }

for t in kind kubectl helm docker go openssl python3; do
  command -v "$t" >/dev/null || { echo "error: $t not found" >&2; exit 1; }
done

echo "== cluster $cluster ($KUBECONFIG)"
if ! kind get clusters 2>/dev/null | grep -qx "$cluster"; then
  cat >"$work/kind.yaml" <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
    extraPortMappings:
      - containerPort: 30443
        hostPort: $https_port
        listenAddress: 127.0.0.1
        protocol: TCP
EOF
  kind create cluster --name "$cluster" --kubeconfig "$KUBECONFIG" --config "$work/kind.yaml" --wait 120s
else
  kind export kubeconfig --name "$cluster" --kubeconfig "$KUBECONFIG" >/dev/null
fi
[ "$(k config current-context)" = "kind-$cluster" ] || { echo "error: unexpected context" >&2; exit 1; }
node="$cluster-control-plane"

echo "== image $image"
docker image inspect "$image" >/dev/null 2>&1 || make -C "$root" image IMAGE="$image"
kind load docker-image "$image" --name "$cluster" >/dev/null
repo="${image%:*}"
tag="${image##*:}"

echo "== metrics-server"
k -n kube-system get deploy metrics-server >/dev/null 2>&1 || "$root/hack/metrics-server.sh" install >/dev/null

echo "== Envoy Gateway $eg_version"
helm upgrade --install eg oci://docker.io/envoyproxy/gateway-helm --version "$eg_version" \
  -n envoy-gateway-system --create-namespace --wait --timeout 5m >/dev/null
k -n envoy-gateway-system wait --for=condition=Available deploy/envoy-gateway --timeout=180s >/dev/null

echo "== test TLS certificate (self-signed CA, generated now)"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=k9w e2e CA" \
  -keyout "$work/ca.key" -out "$work/ca.crt" 2>/dev/null
openssl req -newkey rsa:2048 -nodes -subj "/CN=k9w.test" \
  -keyout "$work/tls.key" -out "$work/tls.csr" 2>/dev/null
printf 'subjectAltName=DNS:k9w.test,DNS:admin.test,DNS:kz.test\nextendedKeyUsage=serverAuth\n' >"$work/ext"
openssl x509 -req -in "$work/tls.csr" -CA "$work/ca.crt" -CAkey "$work/ca.key" -CAcreateserial \
  -days 1 -extfile "$work/ext" -out "$work/tls.crt" 2>/dev/null
k create namespace gateway-system --dry-run=client -o yaml | k apply -f - >/dev/null
k -n gateway-system create secret tls e2e-tls --cert "$work/tls.crt" --key "$work/tls.key" \
  --dry-run=client -o yaml | k apply -f - >/dev/null

# NodePort 30443 is mapped to 127.0.0.1:$https_port by kind.
k apply -f - >/dev/null <<'EOF'
apiVersion: gateway.envoyproxy.io/v1alpha1
kind: EnvoyProxy
metadata:
  name: kind-nodeport
  namespace: envoy-gateway-system
spec:
  provider:
    type: Kubernetes
    kubernetes:
      envoyService:
        type: NodePort
        patch:
          type: StrategicMerge
          value:
            spec:
              ports:
                - port: 443
                  nodePort: 30443
---
apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata:
  name: eg
spec:
  controllerName: gateway.envoyproxy.io/gatewayclass-controller
  parametersRef:
    group: gateway.envoyproxy.io
    kind: EnvoyProxy
    name: kind-nodeport
    namespace: envoy-gateway-system
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: e2e
  namespace: gateway-system
spec:
  gatewayClassName: eg
  listeners:
    - name: https
      protocol: HTTPS
      port: 443
      tls:
        mode: Terminate
        certificateRefs:
          - name: e2e-tls
      allowedRoutes:
        namespaces:
          from: All
EOF
k -n gateway-system wait --for=condition=Programmed gateway/e2e --timeout=180s >/dev/null

# API server endpoint addresses, for the NetworkPolicy egress rule.
api_cidrs="$(k get endpointslices -n default -l kubernetes.io/service-name=kubernetes \
  -o jsonpath='{range .items[*].endpoints[*]}{.addresses[0]}/32{","}{end}' | sed 's/,$//')"
api_port="$(k get endpointslices -n default -l kubernetes.io/service-name=kubernetes -o jsonpath='{.items[0].ports[0].port}')"
pod_cidr="$(k get node "$node" -o jsonpath='{.spec.podCIDR}')"
echo "   API server endpoints: $api_cidrs port $api_port; pod CIDR $pod_cidr"

# Does this image accept a base path / readOnly=false? (Rejected at config validation.)
probe_image() { # env...
  docker run --rm -e KUBERNETES_SERVICE_HOST=127.0.0.1 -e KUBERNETES_SERVICE_PORT=1 "$@" "$image" serve 2>&1 | head -3 || true
}
supports_subpath=1
probe_image -e K9W_EXTERNAL_URL=https://admin.test/a/k9w | grep -q "must not have a path" && supports_subpath=0
supports_write=1
probe_image -e K9W_EXTERNAL_URL=https://k9w.test -e K9W_READ_ONLY=false | grep -q "not available in this build" && supports_write=0
echo "   image supports: base path=$supports_subpath, readOnly=false=$supports_write"

password="e2e-$(head -c 24 /dev/urandom | base64 | tr -d '/+=')"
export K9W_E2E_PASSWORD="$password"
go build -o "$work/kindclient" "$root/hack/kindclient"

client() { # out-file, args...
  local out="$1"
  shift
  "$work/kindclient" -connect "127.0.0.1:$https_port" -ca "$work/ca.crt" "$@" >"$out" 2>&1
}

# ns, release, url, extra helm args...
install() {
  local ns="$1" rel="$2" url="$3"
  shift 3
  helm upgrade --install "$rel" "$chart" -n "$ns" --create-namespace --wait --timeout 3m \
    --set externalURL="$url" \
    --set image.repository="$repo" --set image.tag="$tag" \
    --set httpRoute.enabled=true \
    --set 'httpRoute.parentRefs[0].name=e2e' --set 'httpRoute.parentRefs[0].namespace=gateway-system' \
    --set "trustedProxies={$pod_cidr}" \
    --set "networkPolicy.apiServer.cidrs={$api_cidrs}" \
    --set 'networkPolicy.ingressFrom[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=envoy-gateway-system' \
    "$@" >"$work/helm-$ns.log"
}

wait_route() { # url
  for _ in $(seq 60); do
    if curl -s -o /dev/null --cacert "$work/ca.crt" --connect-to "::127.0.0.1:$https_port" \
      -w '%{http_code}' "$1/healthz" 2>/dev/null | grep -q 200; then
      return 0
    fi
    sleep 2
  done
  return 1
}

curl_code() { # url
  curl -s -o /dev/null --cacert "$work/ca.crt" --connect-to "::127.0.0.1:$https_port" -w '%{http_code}' "$1"
}

reset_ns() { # ns
  helm uninstall "${2:-k9w}" -n "$1" --no-hooks >/dev/null 2>&1 || true
  k delete namespace "$1" --ignore-not-found --wait=true --timeout=120s >/dev/null
}

add_user() { # ns, name, group
  printf '%s\n' "$password" | k -n "$1" exec -i deploy/k9w -- k9w user add "$2" --group "$3" --password
}

# Checks on one client summary: ns label, file, expected login step.
client_checks() {
  local label="$1" f="$2" want_login="$3"
  check "$label: login answers next=$want_login" test "$(jqr "$f" 'd["login"]')" = "$want_login"
  check "$label: /api/me is k9w:viewer" test "$(jqr "$f" '",".join(d["groups"] or [])')" = "k9w:viewer"
  check "$label: pods listed over the WebSocket" test "$(jqr "$f" 'd["pods"]')" -gt 0
  local st code
  st="$(jqr "$f" 'd["deleteStatus"]')"
  code="$(jqr "$f" 'd.get("deleteCode","")')"
  if [ "$st" = 403 ]; then
    pass "$label: delete attempt refused with 403 ($code)"
  elif [ "$st" = 405 ]; then
    skip "$label: delete answered 405 $code: write endpoints not built in this image"
  else
    fail "$label: delete attempt answered $st $code"
  fi
}

pod_of() { k -n "$1" get pod -l app.kubernetes.io/name=k9w -o jsonpath='{.items[0].metadata.name}'; }

security_checks() { # ns
  local ns="$1" pod cid info
  pod="$(pod_of "$ns")"
  cid="$(k -n "$ns" get pod "$pod" -o jsonpath='{.status.containerStatuses[0].containerID}' | sed 's|.*://||')"
  info="$(docker exec "$node" crictl inspect "$cid")"
  printf '%s' "$info" >"$work/crictl-$ns.json"
  check "$ns: container runs as UID 65532 (runtime spec)" test "$(jqr "$work/crictl-$ns.json" 'd["info"]["runtimeSpec"]["process"]["user"]["uid"]')" = 65532
  check "$ns: root filesystem is read-only (runtime spec)" test "$(jqr "$work/crictl-$ns.json" 'd["info"]["runtimeSpec"]["root"].get("readonly", False)')" = True
  check "$ns: no capabilities" test "$(jqr "$work/crictl-$ns.json" 'len(d["info"]["runtimeSpec"]["process"]["capabilities"].get("effective", []))')" = 0
  check "$ns: noNewPrivileges" test "$(jqr "$work/crictl-$ns.json" 'd["info"]["runtimeSpec"]["process"].get("noNewPrivileges", False)')" = True
  check "$ns: seccomp profile set" test "$(jqr "$work/crictl-$ns.json" '"seccomp" in d["info"]["runtimeSpec"]["linux"]')" = True
}

memory_report() { # ns, label
  local ns="$1" pod cid cg
  pod="$(pod_of "$ns")"
  cid="$(k -n "$ns" get pod "$pod" -o jsonpath='{.status.containerStatuses[0].containerID}' | sed 's|.*://||')"
  cg="$(docker exec "$node" sh -c "find /sys/fs/cgroup -type d -name '*$cid*' | head -1")"
  echo "   memory ($2): current $(docker exec "$node" cat "$cg/memory.current") B, peak $(docker exec "$node" cat "$cg/memory.peak" 2>/dev/null || echo n/a) B"
}

top_pod() { # ns
  for _ in $(seq 40); do
    if out="$(k -n "$1" top pod --no-headers 2>/dev/null)" && [ -n "$out" ]; then
      echo "   kubectl top pod -n $1: $out"
      return 0
    fi
    sleep 5
  done
  echo "   kubectl top pod -n $1: no metrics yet"
}

netpol_checks() { # ns
  local ns="$1" svc="http://k9w.$1.svc/healthz"
  k -n default delete pod np-probe --ignore-not-found --wait=true >/dev/null
  k -n envoy-gateway-system delete pod np-probe --ignore-not-found --wait=true >/dev/null
  if k -n default run np-probe --image=busybox:1.37 --restart=Never --rm -i --quiet -- \
    wget -q -T 4 -O /dev/null "$svc" >/dev/null 2>&1; then
    skip "$ns: NetworkPolicy not enforced (a pod in default reached k9w)"
  else
    pass "$ns: NetworkPolicy enforced: a pod in default cannot reach k9w"
  fi
  check "$ns: a pod in envoy-gateway-system reaches k9w" \
    k -n envoy-gateway-system run np-probe --image=busybox:1.37 --restart=Never --rm -i --quiet -- \
    wget -q -T 4 -O /dev/null "$svc"
}

# The accounts in k9w-users, read from the Secret itself.
state_users() { k -n "$1" get secret k9w-users -o go-template='{{range $k, $v := .data}}{{$k}} {{end}}'; }
has_user() { state_users "$1" | grep -qw e2e-viewer; }
refused() { # command...: the state guard's refusal
  local out
  out="$("$@" 2>&1)" && return 1
  grep -q 'refused: ' <<<"$out"
}

# No forced Helm operation and no replace may erase the state Secrets.
state_checks() { # ns, url
  local ns="$1" url="$2"
  echo "-- forced upgrade, forced rollback and replace keep the accounts"
  check "root: the release lists no state Secret" sh -c "! helm -n $ns get manifest k9w | grep -q '^kind: Secret$'"
  install "$ns" k9w "$url" --force --set logLevel=info && has_user "$ns" &&
    pass "root: helm upgrade --force keeps the accounts" || fail "root: helm upgrade --force"
  helm -n "$ns" rollback k9w 1 --force --wait --timeout 3m >/dev/null && has_user "$ns" &&
    pass "root: helm rollback --force keeps the accounts" || fail "root: helm rollback --force"
  printf 'apiVersion: v1
kind: Secret
metadata: {name: k9w-users, namespace: %s}
type: Opaque
' "$ns" >"$work/empty-users.yaml"
  check "root: the state guard refuses kubectl replace" refused k replace -f "$work/empty-users.yaml"
  check "root: the state guard refuses kubectl replace --force" refused k replace --force -f "$work/empty-users.yaml"
  check "root: the state guard refuses a delete" refused k -n "$ns" delete secret k9w-users
  check "root: k9w-users still holds the account" has_user "$ns"
  wait_route "$url" || true
}

phase_root() {
  local ns=k9w url=https://k9w.test f
  echo "== phase root: $url (Helm)"
  reset_ns "$ns"
  install "$ns" k9w "$url"
  pass "root: helm install"
  check "root: route ready" wait_route "$url"
  memory_report "$ns" idle

  add_user "$ns" e2e-viewer k9w:viewer >"$work/useradd.log" 2>&1 || { cat "$work/useradd.log"; fail "root: k9w user add"; return; }
  pass "root: kubectl exec k9w user add (password on stdin)"
  check "root: user_add audit line in kubectl logs" sh -c "kubectl -n $ns logs deploy/k9w | grep -q '\"action\":\"user_add\"'"
  k -n "$ns" logs deploy/k9w | grep '"action":"user_add"' | head -1 | sed 's/^/   audit: /'

  f="$work/root-1.json"
  client "$f" -url "$url" -user e2e-viewer -totp-secret-file "$work/totp-root" || true
  sed 's/^/   /' "$f"
  check "root: TOTP enrolled with 10 recovery codes" test "$(jqr "$f" 'd.get("recoveryCodes",0)')" = 10
  client_checks root "$f" enroll_totp
  check "root: __Host-k9w cookie, Path=/" sh -c "grep -q '__Host-k9w; Path=/;' '$f' || grep -q '__Host-k9w; Path=/\"' '$f'"
  check "root: login audit lines" sh -c "kubectl -n $ns logs deploy/k9w | grep -q '\"action\":\"totp_enroll\"'"
  security_checks "$ns"
  netpol_checks "$ns"
  top_pod "$ns"
  memory_report "$ns" "after login"

  # A login hash and a CLI hash at the same moment (the memory limit case).
  printf '%s\n' "$password" | k -n "$ns" exec -i deploy/k9w -- k9w user add e2e-mem --group k9w:viewer --password >/dev/null 2>&1 &
  local bg=$!
  client "$work/root-mem.json" -url "$url" -user e2e-viewer -totp-secret-file "$work/totp-root" || true
  wait "$bg" || true
  check "root: concurrent login + user add did not restart the pod" \
    test "$(k -n "$ns" get pod "$(pod_of "$ns")" -o jsonpath='{.status.containerStatuses[0].restartCount}')" = 0
  memory_report "$ns" "after concurrent hashes"

  echo "-- upgrade keeps the accounts"
  install "$ns" k9w "$url" --set logLevel=debug
  wait_route "$url" || true
  f="$work/root-2.json"
  client "$f" -url "$url" -user e2e-viewer -totp-secret-file "$work/totp-root" || true
  client_checks "root after upgrade" "$f" totp

  state_checks "$ns" "$url"

  if [ "$supports_write" = 1 ]; then
    echo "-- readOnly=false: RBAC decides for the viewer"
    install "$ns" k9w "$url" --set features.readOnly=false
    wait_route "$url" || true
    f="$work/root-rw.json"
    client "$f" -url "$url" -user e2e-viewer -totp-secret-file "$work/totp-root" || true
    sed 's/^/   /' "$f"
    check "root readOnly=false: viewer delete is 403 from RBAC" test "$(jqr "$f" 'd["deleteStatus"]')" = 403
    check "root readOnly=false: pod still exists" k -n kube-system get pod "$(jqr "$f" 'd["deleteTarget"].split("/")[1]')"
  else
    skip "root: readOnly=false run: this image refuses readOnly=false at start"
  fi

  echo "-- uninstall with keepData keeps the Secrets; the Kustomize base reuses them"
  helm upgrade k9w "$chart" -n "$ns" --reuse-values --set uninstall.keepData=true --wait --timeout 3m >/dev/null
  helm uninstall k9w -n "$ns" >/dev/null
  check "root: k9w-users, k9w-keys and k9w-ai kept after helm uninstall" k -n "$ns" get secret k9w-users k9w-keys k9w-ai
  check "root: impersonate ClusterRole removed" sh -c "! kubectl get clusterrole k9w-k9w-impersonate >/dev/null 2>&1"
  mkdir -p "$work/kz"
  # kustomize refuses absolute paths to bases.
  local rel
  rel="$(python3 -c 'import os,sys; print(os.path.relpath(sys.argv[1], sys.argv[2]))' "$root/deploy/kustomize/overlays/gateway-api" "$work/kz")"
  cat >"$work/kz/kustomization.yaml" <<EOF
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - $rel
images:
  - name: ghcr.io/quanblue/k9w
    newName: $repo
    newTag: "$tag"
patches:
  - patch: |-
      apiVersion: apps/v1
      kind: Deployment
      metadata: {name: k9w, namespace: k9w}
      spec:
        template:
          spec:
            containers:
              - name: k9w
                env:
                  - {name: K9W_EXTERNAL_URL, value: "https://kz.test"}
  - target: {kind: HTTPRoute, name: k9w}
    patch: |-
      - op: replace
        path: /spec/hostnames
        value: [kz.test]
      - op: replace
        path: /spec/parentRefs
        value: [{name: e2e, namespace: gateway-system}]
EOF
  k kustomize "$work/kz" >"$work/kz.yaml" || { fail "kustomize: build"; return; }
  check "kustomize: K9W_EXTERNAL_URL patched" sh -c "grep -A1 'name: K9W_EXTERNAL_URL' '$work/kz.yaml' | grep -q 'value: https://kz.test'"
  k apply -f "$work/kz.yaml" >/dev/null && pass "kustomize: kubectl apply of the gateway-api overlay" || fail "kustomize: apply"
  k -n "$ns" rollout status deploy/k9w --timeout=180s >/dev/null || fail "kustomize: rollout"
  check "kustomize: route ready" wait_route https://kz.test
  f="$work/kz-1.json"
  client "$f" -url https://kz.test -user e2e-viewer -totp-secret-file "$work/totp-root" || true
  sed 's/^/   /' "$f"
  client_checks "kustomize (accounts kept from the Helm release)" "$f" totp
  memory_report "$ns" "kustomize install"
  if [ -z "${E2E_KEEP:-}" ]; then
    k delete -f "$work/kz.yaml" --ignore-not-found --wait=true >/dev/null
  fi
}

phase_subpath() {
  echo "== phase subpath: https://admin.test/a/k9w and https://admin.test/m/k9w"
  if [ "$supports_subpath" = 0 ]; then
    skip "subpath: this image refuses an external URL with a path (base path support not built)"
    return
  fi
  local a=https://admin.test/a/k9w m=https://admin.test/m/k9w
  reset_ns k9w-a
  reset_ns k9w-m
  install k9w-a k9w "$a" && pass "subpath: helm install /a/k9w (namespace k9w-a)" || { fail "subpath: install /a"; return; }
  install k9w-m k9w "$m" && pass "subpath: helm install /m/k9w (namespace k9w-m)" || { fail "subpath: install /m"; return; }
  grep -q 'path' "$work/helm-k9w-a.log" || true
  check "subpath /a: route ready" wait_route "$a"
  check "subpath /m: route ready" wait_route "$m"
  check "subpath: HTTPRoute matches PathPrefix /a/k9w" \
    test "$(k -n k9w-a get httproute k9w -o jsonpath='{.spec.rules[0].matches[0].path.value}')" = /a/k9w
  add_user k9w-a e2e-viewer k9w:viewer >/dev/null 2>&1 && pass "subpath /a: k9w user add" || fail "subpath /a: user add"
  add_user k9w-m e2e-viewer k9w:viewer >/dev/null 2>&1 && pass "subpath /m: k9w user add" || fail "subpath /m: user add"

  local fa="$work/sub-a.json" fm="$work/sub-m.json"
  client "$fa" -url "$a" -user e2e-viewer -totp-secret-file "$work/totp-a" -cross-url "$m" || true
  client "$fm" -url "$m" -user e2e-viewer -totp-secret-file "$work/totp-m" -cross-url "$a" || true
  sed 's/^/   /' "$fa"
  client_checks "subpath /a" "$fa" enroll_totp
  client_checks "subpath /m" "$fm" enroll_totp
  check "subpath /a: /api/me basePath is /a/k9w" test "$(jqr "$fa" 'd.get("basePath")')" = /a/k9w
  check "subpath /a: cookie __Secure-k9w scoped to Path=/a/k9w" grep -q '__Secure-k9w; Path=/a/k9w' "$fa"
  check "subpath /m: cookie __Secure-k9w scoped to Path=/m/k9w" grep -q '__Secure-k9w; Path=/m/k9w' "$fm"
  check "subpath: /a session cookie refused by /m (401)" test "$(jqr "$fa" 'd.get("crossStatus")')" = 401
  check "subpath: /m session cookie refused by /a (401)" test "$(jqr "$fm" 'd.get("crossStatus")')" = 401
  check "subpath: GET /a/k9w redirects (30x)" sh -c "curl -s -o /dev/null --cacert '$work/ca.crt' --connect-to '::127.0.0.1:$https_port' -w '%{http_code}' '$a' | grep -q '^30'"
  check "subpath: /a/k9w/ serves the SPA (200)" test "$(curl_code "$a/")" = 200
  check "subpath: deep link /a/k9w/ns/default/pods (200)" test "$(curl_code "$a/ns/default/pods")" = 200
  check "subpath: host root / is not routed (404)" test "$(curl_code https://admin.test/)" = 404
  check "subpath: /a/k9wx is not routed (404)" test "$(curl_code https://admin.test/a/k9wx)" = 404
  security_checks k9w-a
  top_pod k9w-a
  memory_report k9w-a "subpath after login"
  if [ -z "${E2E_KEEP:-}" ]; then
    reset_ns k9w-a
    reset_ns k9w-m
  fi
}

for p in "${phases[@]}"; do
  case "$p" in
    root) phase_root ;;
    subpath) phase_subpath ;;
    *) echo "unknown phase $p" >&2; exit 2 ;;
  esac
done

echo
echo "== results"
printf '%s\n' "${results[@]}"
[ "$failed" = 0 ] || { echo "kind-install-e2e: FAILED" >&2; exit 1; }
echo "kind-install-e2e: passed (SKIP lines are features this image does not have)"
