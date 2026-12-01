#!/usr/bin/env bash
# Lints the Helm chart and the Kustomize overlays:
#   helm lint, helm template with several value sets, cases the schema or the
#   templates must refuse, and kubeconform on every rendered output.
# Needs helm, kubectl (kustomize) and go (kubeconform runs through `go run`).
# KUBE_VERSION selects the Kubernetes schemas (default 1.34.0).
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
chart="$root/deploy/helm/k9w"
kube_version="${KUBE_VERSION:-1.34.0}"
KUBECONFORM="go run github.com/yannh/kubeconform/cmd/kubeconform@v0.8.0"
# Gateway API CRD schemas (HTTPRoute) come from the community CRD catalog.
crd_schemas='https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json'

out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT
fail=0

url=(--set externalURL=https://k9w.example.com)

# name, helm args...
good() {
  local name="$1"
  shift
  if helm template k9w "$chart" -n k9w "$@" >"$out/$name.yaml" 2>"$out/$name.err"; then
    echo "ok    render  $name"
  else
    echo "FAIL  render  $name"
    sed 's/^/      /' "$out/$name.err"
    fail=1
  fi
}

# name, expected message (substring), helm args...
bad() {
  local name="$1" want="$2"
  shift 2
  if helm template k9w "$chart" -n k9w "$@" >/dev/null 2>"$out/err"; then
    echo "FAIL  refuse  $name: rendered, expected an error"
    fail=1
  elif grep -qF -- "$want" "$out/err"; then
    echo "ok    refuse  $name"
  else
    echo "FAIL  refuse  $name: error does not mention '$want':"
    sed 's/^/      /' "$out/err"
    fail=1
  fi
}

echo "== helm lint"
helm lint --strict "$chart" "${url[@]}" >"$out/lint" 2>&1 || { cat "$out/lint"; fail=1; }
helm lint --strict "$chart" --set externalURL=https://admin.example.com/a/k9w \
  --set ingress.enabled=true --set ingress.tls.secretName=tls >>"$out/lint" 2>&1 || { cat "$out/lint"; fail=1; }
[ "$fail" = 0 ] && echo "ok    lint"

echo "== render"
good defaults "${url[@]}"
good subpath --set externalURL=https://admin.example.com/a/k9w
good ingress-root "${url[@]}" --set ingress.enabled=true --set ingress.className=nginx --set ingress.tls.secretName=k9w-tls
good ingress-subpath --set externalURL=https://admin.example.com/a/k9w/ --set ingress.enabled=true --set ingress.tls.secretName=k9w-tls
good httproute --set externalURL=https://admin.example.com/m/k9w --set httpRoute.enabled=true \
  --set 'httpRoute.parentRefs[0].name=public' --set 'httpRoute.parentRefs[0].namespace=gateway-system'
good features "${url[@]}" --set features.exec=true --set features.readOnly=false --set auth.totpIssuer='Acme Corp' \
  --set execIdleTimeout=5m --set 'trustedProxies={10.244.0.0/16,10.0.0.1}'
good no-netpol-no-bindings "${url[@]}" --set networkPolicy.enabled=false --set rbac.createDefaultBindings=false
good netpol-strict "${url[@]}" --set networkPolicy.strict=true --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}"
good netpol-locked "${url[@]}" --set 'networkPolicy.apiServer.cidrs={172.18.0.2/32}' \
  --set 'networkPolicy.ingressFrom[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=envoy-gateway-system'
good clusters-netpol "${url[@]}" --set 'clusters.allowCidrs={10.96.0.0/12}' --set 'clusters.denyCidrs={10.9.0.0/16,192.168.0.0/16}' \
  --set 'networkPolicy.egressToClusters[0].cidrs={203.0.113.10/32,198.51.100.0/24}' --set 'networkPolicy.egressToClusters[0].ports={6443}' \
  --set 'networkPolicy.egressToClusters[1].cidrs={192.0.2.0/24}'
good ai-cidrs "${url[@]}" --set 'ai.allowCidrs={127.0.0.0/8}' --set 'ai.denyCidrs={10.244.0.0/16,10.96.0.0/12}'
good volstats "${url[@]}" --set volumeStats.enabled=true --set volumeStats.insecureSkipTLSVerify=true --set 'networkPolicy.kubelet.cidrs={10.0.0.0/24}'
good volstats-ca "${url[@]}" --set volumeStats.enabled=true --set volumeStats.caConfigMap=kubelet-ca --set volumeStats.port=10255
good volstats-strict "${url[@]}" --set volumeStats.enabled=true --set networkPolicy.strict=true --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}" --set 'networkPolicy.kubelet.cidrs={10.0.0.0/24}'
good port-forward "${url[@]}" --set features.portForward=true
good port-forward-origin "${url[@]}" --set features.portForward=true --set portForwardOrigin=https://pf.example.com
good digest "${url[@]}" --set image.digest=sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
good loopback-http --set externalURL=http://127.0.0.1:8080
good viewer-only "${url[@]}" --set 'auth.groups={k9w:viewer}'
good rbac-namespaces "${url[@]}" --set 'rbac.namespaces={a,b}' --set 'protectedNamespaces={vault}'
good rbac-cluster-wide "${url[@]}" --set rbac.editorClusterWide=true
good persistence "${url[@]}" --set persistence.enabled=true --set persistence.size=5Gi --set persistence.storageClass=fast
good persistence-existing "${url[@]}" --set persistence.enabled=true --set persistence.existingClaim=my-data
bad persistence-bad-size "size" "${url[@]}" --set persistence.enabled=true --set persistence.size=lots
# The chart runs exactly one pod (a ReadWriteOnce volume cannot be shared): there is no replicaCount to raise.
bad persistence-replicas "replicaCount" "${url[@]}" --set persistence.enabled=true --set replicaCount=2
ai=(--set ai.enabled=true --set ai.existingSecret=k9w-ai-keys
  --set 'ai.config.providers[0].id=claude' --set 'ai.config.providers[0].type=anthropic'
  --set 'ai.config.providers[0].apiKeyFile=/etc/k9w/ai/keys/anthropic'
  --set 'ai.config.providers[0].models[0].id=claude-opus-5-5')
good ai "${url[@]}" "${ai[@]}"
good ai-netpol "${url[@]}" "${ai[@]}" --set networkPolicy.ai.enabled=true --set 'networkPolicy.ai.to[0].ipBlock.cidr=203.0.113.0/24'
# No ai.config: an admin sets the assistant up in the admin console.
good ai-web-only "${url[@]}" --set ai.enabled=true
# The metrics source: a Prometheus in the same file as the providers, its secret and CA as files, and its egress.
prom=(--set ai.metrics.prometheus.url=http://prometheus-server.monitoring:9090)
good ai-prom "${url[@]}" "${ai[@]}" "${prom[@]}"
good ai-prom-full "${url[@]}" "${ai[@]}" --set ai.metrics.prometheus.url=https://prom.example.com --set ai.metrics.prometheus.auth.type=basic \
  --set ai.metrics.prometheus.auth.username=k9w --set ai.metrics.prometheus.auth.existingSecret=prom-auth --set ai.metrics.prometheus.auth.secretKey=password \
  --set ai.metrics.prometheus.caConfigMap=prom-ca --set ai.metrics.prometheus.timeout=20s --set ai.metrics.prometheus.allowRawPromQL=true \
  --set networkPolicy.prometheus.enabled=true --set 'networkPolicy.prometheus.to[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=monitoring' \
  --set 'networkPolicy.prometheus.ports={9090}'
good ai-prom-strict "${url[@]}" "${ai[@]}" "${prom[@]}" --set networkPolicy.strict=true --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" \
  --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}" --set networkPolicy.ai.enabled=true --set 'networkPolicy.ai.to[0].ipBlock.cidr=203.0.113.0/24' \
  --set networkPolicy.prometheus.enabled=true --set 'networkPolicy.prometheus.to[0].ipBlock.cidr=10.0.0.0/24'
bad ai-prom-no-config "ai.metrics.prometheus.url needs ai.config" "${url[@]}" --set ai.enabled=true "${prom[@]}"
bad ai-prom-bad-url "url" "${url[@]}" "${ai[@]}" --set ai.metrics.prometheus.url=ftp://prom
bad ai-prom-bad-auth "type" "${url[@]}" "${ai[@]}" "${prom[@]}" --set ai.metrics.prometheus.auth.type=digest
bad ai-prom-strict "networkPolicy.prometheus.to is empty" "${url[@]}" "${ai[@]}" "${prom[@]}" --set networkPolicy.strict=true \
  --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}" \
  --set networkPolicy.ai.enabled=true --set 'networkPolicy.ai.to[0].ipBlock.cidr=203.0.113.0/24' --set networkPolicy.prometheus.enabled=true
good ai-web-only-secret "${url[@]}" --set ai.enabled=true --set ai.existingSecret=k9w-ai-keys

# Rendered facts of the metrics source.
grep -q 'secretFile: /etc/k9w/ai/prom-secret/secret' "$out/ai-prom-full.yaml" || { echo "FAIL  ai-prom-full: the secret file is not in the config"; fail=1; }
grep -q 'caFile: /etc/k9w/ai/prom-ca/ca.crt' "$out/ai-prom-full.yaml" || { echo "FAIL  ai-prom-full: the CA file is not in the config"; fail=1; }
grep -q 'secretName: prom-auth' "$out/ai-prom-full.yaml" || { echo "FAIL  ai-prom-full: the secret is not mounted"; fail=1; }
grep -q 'name: prom-ca' "$out/ai-prom-full.yaml" || { echo "FAIL  ai-prom-full: the CA ConfigMap is not mounted"; fail=1; }
grep -q 'port: 9090' "$out/ai-prom-full.yaml" || { echo "FAIL  ai-prom-full: no egress to the Prometheus port"; fail=1; }
grep -q 'url: http://prometheus-server.monitoring:9090' "$out/ai-prom.yaml" || { echo "FAIL  ai-prom: the url is not in the config"; fail=1; }
! grep -q 'prom-secret' "$out/ai-prom.yaml" || { echo "FAIL  ai-prom: a secret is mounted without auth"; fail=1; }
! grep -q 'metrics:' "$out/ai.yaml" || { echo "FAIL  ai: metrics in the config without a url"; fail=1; }

# Persistence: a PVC (unless existingClaim), the data dir, a writable group, one pod that is replaced, not overlapped.
grep -q 'kind: PersistentVolumeClaim' "$out/persistence.yaml" || { echo "FAIL  persistence: no PVC"; fail=1; }
grep -q 'storageClassName: "fast"' "$out/persistence.yaml" || { echo "FAIL  persistence: no storageClass"; fail=1; }
grep -q 'K9W_DATA_DIR' "$out/persistence.yaml" || { echo "FAIL  persistence: no data dir"; fail=1; }
grep -q 'fsGroup: 65532' "$out/persistence.yaml" || { echo "FAIL  persistence: no fsGroup"; fail=1; }
grep -q 'type: Recreate' "$out/persistence.yaml" || { echo "FAIL  persistence: strategy is not Recreate"; fail=1; }
grep -q 'claimName: my-data' "$out/persistence-existing.yaml" || { echo "FAIL  persistence-existing: claim not mounted"; fail=1; }
! grep -q 'kind: PersistentVolumeClaim' "$out/persistence-existing.yaml" || { echo "FAIL  persistence-existing: a PVC was created"; fail=1; }
! grep -q 'K9W_DATA_DIR' "$out/defaults.yaml" || { echo "FAIL  defaults: a data dir without persistence"; fail=1; }

# Rendered facts the e2e relies on.
grep -q 'path: /a/k9w$' "$out/ingress-subpath.yaml" || { echo "FAIL  ingress-subpath: path /a/k9w missing"; fail=1; }
grep -q 'value: /m/k9w$' "$out/httproute.yaml" || { echo "FAIL  httproute: PathPrefix /m/k9w missing"; fail=1; }
if grep -v '^ *#' "$out"/ingress-*.yaml "$out/httproute.yaml" | grep -qiE 'rewrite|strip'; then
  echo "FAIL  a rewrite or strip setting was rendered"
  fail=1
fi
grep -q 'resourceNames:' "$out/defaults.yaml" || { echo "FAIL  impersonate ClusterRole has no resourceNames"; fail=1; }
if grep -q 'name: .*-editor' "$out/viewer-only.yaml"; then
  echo "FAIL  viewer-only: an editor binding was rendered"
  fail=1
fi

# Least-privilege RBAC: neither the built-in "edit" nor a Secret reaches an
# editor by default, and the release namespace is protected inside k9w.
for f in defaults rbac-namespaces rbac-cluster-wide; do
  if grep -qE '^  name: (edit|view)$' "$out/$f.yaml"; then
    echo "FAIL  $f: the built-in edit or view role is bound"
    fail=1
  fi
  # The only rule naming Secrets is k9w's own Role (get and update, by name).
  if [ "$(grep -cE 'resources: .*secrets' "$out/$f.yaml")" != 1 ]; then
    echo "FAIL  $f: a role other than k9w's own Secrets Role grants Secrets"
    fail=1
  fi
  grep -q 'name: POD_NAMESPACE' "$out/$f.yaml" || { echo "FAIL  $f: POD_NAMESPACE missing"; fail=1; }
  # Without protectedNamespaces the variable is left out: the pod namespace is the default.
  if [ "$f" = defaults ] || [ "$f" = rbac-cluster-wide ]; then
    ! grep -q "name: K9W_PROTECTED_NAMESPACES" "$out/$f.yaml" || { echo "FAIL  $f: K9W_PROTECTED_NAMESPACES set without protectedNamespaces"; fail=1; }
  fi
done
# By default editors get no write binding at all, only the cluster-wide view.
if grep -q 'kind: RoleBinding' "$out/defaults.yaml" && grep -B2 -A12 'kind: RoleBinding' "$out/defaults.yaml" | grep -q -- '-edit$'; then
  echo "FAIL  defaults: an edit RoleBinding was rendered"
  fail=1
fi
grep -q 'name: k9w-k9w-editor-view' "$out/defaults.yaml" || { echo "FAIL  defaults: editors have no cluster-wide view"; fail=1; }
# rbac.namespaces=[a,b]: one RoleBinding of the edit role in each, none in the release namespace.
for n in a b; do
  grep -A3 'kind: RoleBinding' "$out/rbac-namespaces.yaml" | grep -q "namespace: $n$" || { echo "FAIL  rbac-namespaces: no RoleBinding in $n"; fail=1; }
done
if [ "$(grep -c '^kind: RoleBinding$' "$out/rbac-namespaces.yaml")" != 3 ]; then
  echo "FAIL  rbac-namespaces: expected the secrets RoleBinding plus one per namespace"
  fail=1
fi
grep -q 'K9W_PROTECTED_NAMESPACES' -A1 "$out/rbac-namespaces.yaml" && grep -A1 'K9W_PROTECTED_NAMESPACES' "$out/rbac-namespaces.yaml" | grep -q 'value: "k9w,vault"' || { echo "FAIL  rbac-namespaces: protected namespaces are not k9w,vault"; fail=1; }
# editorClusterWide: a ClusterRoleBinding of the edit role and no RoleBinding for editors.
grep -A14 'name: k9w-k9w-editor$' "$out/rbac-cluster-wide.yaml" | grep -q 'name: k9w-k9w-edit$' || { echo "FAIL  rbac-cluster-wide: editors are not bound cluster-wide"; fail=1; }

# Volume statistics: off by default, and then nothing of it is rendered. When on, the
# dedicated ServiceAccount may only list nodes and read nodes/stats (never nodes/proxy),
# k9w's own account may only create tokens for that account, and egress to the kubelets is open.
for pat in 'volstats' 'K9W_VOLUME_STATS' 'nodes/stats' 'serviceaccounts/token'; do
  if grep -q "$pat" "$out/defaults.yaml"; then
    echo "FAIL  defaults: '$pat' was rendered without volumeStats.enabled"
    fail=1
  fi
done
if grep -q 'nodes/proxy' "$out/volstats.yaml" "$out/volstats-ca.yaml" "$out/volstats-strict.yaml"; then
  echo "FAIL  volstats: nodes/proxy was rendered"
  fail=1
fi
grep -B1 -A4 'resources: \[nodes\]' "$out/volstats.yaml" | grep -q 'verbs: \[get, list\]' || { echo "FAIL  volstats: the ClusterRole does not read nodes with get, list"; fail=1; }
grep -A2 'resources: \[nodes/stats\]' "$out/volstats.yaml" | grep -q 'verbs: \[get\]$' || { echo "FAIL  volstats: nodes/stats is not get only"; fail=1; }
grep -A3 'resources: \[serviceaccounts/token\]' "$out/volstats.yaml" | grep -q 'resourceNames: \[k9w-volstats\]' || { echo "FAIL  volstats: the token Role is not limited to one ServiceAccount"; fail=1; }
grep -A3 'resources: \[serviceaccounts/token\]' "$out/volstats.yaml" | grep -q 'verbs: \[create\]' || { echo "FAIL  volstats: the token Role does not create"; fail=1; }
grep -A1 'name: K9W_VOLUME_STATS_SERVICE_ACCOUNT' "$out/volstats.yaml" | grep -q 'value: k9w-volstats' || { echo "FAIL  volstats: K9W_VOLUME_STATS_SERVICE_ACCOUNT is not set"; fail=1; }
grep -A1 'name: K9W_VOLUME_STATS_INSECURE_SKIP_TLS_VERIFY' "$out/volstats.yaml" | grep -q 'value: "true"' || { echo "FAIL  volstats: insecureSkipTLSVerify not passed"; fail=1; }
grep -A1 'name: K9W_VOLUME_STATS_INSECURE_SKIP_TLS_VERIFY' "$out/volstats-ca.yaml" | grep -q 'value: "false"' || { echo "FAIL  volstats-ca: insecureSkipTLSVerify is not false"; fail=1; }
grep -q 'name: K9W_VOLUME_STATS_CA_FILE' "$out/volstats-ca.yaml" || { echo "FAIL  volstats-ca: the CA file is not passed"; fail=1; }
grep -B2 -A6 'port: 10255' "$out/volstats-ca.yaml" | grep -q 'protocol: TCP' || { echo "FAIL  volstats-ca: no egress to the kubelet port"; fail=1; }
grep -A8 'port: 10250' "$out/volstats.yaml" | grep -q 'cidr: 10.0.0.0/24' || { echo "FAIL  volstats: egress to the kubelets is not limited to networkPolicy.kubelet.cidrs"; fail=1; }

grep -q 'checksum/ai-config:' "$out/ai.yaml" || { echo "FAIL  ai: checksum annotation missing"; fail=1; }
if grep -q 'K9W_FEATURE_AI' "$out/defaults.yaml"; then
  echo "FAIL  defaults: the assistant is on"
  fail=1
fi
# The settings Secret k9w-ai is always created and granted by name: get and update, no create.
for f in defaults ai ai-web-only; do
  grep -q '^  name: k9w-ai$' "$out/$f.yaml" || { echo "FAIL  $f: Secret k9w-ai missing"; fail=1; }
  grep -q 'resourceNames: \[k9w-users, k9w-keys, k9w-ai, k9w-clusters\]' "$out/$f.yaml" || { echo "FAIL  $f: Role does not name k9w-ai and k9w-clusters"; fail=1; }
  if grep -A3 'resourceNames: \[k9w-users' "$out/$f.yaml" | grep -q 'create'; then
    echo "FAIL  $f: the Secrets Role grants create"
    fail=1
  fi
done
# With ai.config: the file is mounted and passed. Without it: neither, and no ConfigMap.
grep -q 'K9W_AI_CONFIG' "$out/ai.yaml" || { echo "FAIL  ai: K9W_AI_CONFIG missing"; fail=1; }
grep -q 'K9W_FEATURE_AI' "$out/ai-web-only.yaml" || { echo "FAIL  ai-web-only: the assistant is off"; fail=1; }
for pat in 'K9W_AI_CONFIG' 'name: ai-config' 'checksum/ai-config' 'kind: ConfigMap'; do
  if grep -q "$pat" "$out/ai-web-only.yaml"; then
    echo "FAIL  ai-web-only: '$pat' was rendered"
    fail=1
  fi
done
grep -q 'name: ai-keys' "$out/ai-web-only-secret.yaml" || { echo "FAIL  ai-web-only-secret: key Secret not mounted"; fail=1; }

# Remote clusters: the allow and deny CIDRs reach the server and `k9w cluster`, and
# networkPolicy.egressToClusters adds one egress rule per entry.
grep -A1 'name: K9W_CLUSTER_ALLOW_CIDRS' "$out/clusters-netpol.yaml" | grep -q 'value: "10.96.0.0/12"' || { echo "FAIL  clusters-netpol: K9W_CLUSTER_ALLOW_CIDRS is not set"; fail=1; }
grep -A1 'name: K9W_CLUSTER_DENY_CIDRS' "$out/clusters-netpol.yaml" | grep -q 'value: "10.9.0.0/16,192.168.0.0/16"' || { echo "FAIL  clusters-netpol: K9W_CLUSTER_DENY_CIDRS is not set"; fail=1; }
grep -A1 'name: K9W_AI_ALLOW_CIDRS' "$out/ai-cidrs.yaml" | grep -q 'value: "127.0.0.0/8"' || { echo "FAIL  ai-cidrs: K9W_AI_ALLOW_CIDRS is not set"; fail=1; }
grep -A1 'name: K9W_AI_DENY_CIDRS' "$out/ai-cidrs.yaml" | grep -q 'value: "10.244.0.0/16,10.96.0.0/12"' || { echo "FAIL  ai-cidrs: K9W_AI_DENY_CIDRS is not set"; fail=1; }
grep -A1 'name: K9W_AI_ALLOW_CIDRS' "$out/defaults.yaml" | grep -q 'value: ""' || { echo "FAIL  defaults: K9W_AI_ALLOW_CIDRS is not empty"; fail=1; }
grep -A1 'name: K9W_CLUSTER_ALLOW_CIDRS' "$out/defaults.yaml" | grep -q 'value: ""' || { echo "FAIL  defaults: K9W_CLUSTER_ALLOW_CIDRS is not empty"; fail=1; }
for cidr in 203.0.113.10/32 198.51.100.0/24 192.0.2.0/24; do
  grep -q "cidr: $cidr" "$out/clusters-netpol.yaml" || { echo "FAIL  clusters-netpol: egress to $cidr missing"; fail=1; }
done
grep -B3 -A8 'cidr: 203.0.113.10/32' "$out/clusters-netpol.yaml" | grep -q 'port: 6443' || { echo "FAIL  clusters-netpol: egress ports of the first entry are not 6443"; fail=1; }
# An entry without ports gets the defaults, 443 and 6443.
grep -B8 'cidr: 192.0.2.0/24' "$out/clusters-netpol.yaml" | grep -q 'port: 443' || { echo "FAIL  clusters-netpol: an entry without ports does not get 443"; fail=1; }
if grep -q 'cidr: 203.0.113.10/32' "$out/defaults.yaml"; then
  echo "FAIL  defaults: a cluster egress rule without a configuration"
  fail=1
fi

echo "== refuse"
bad volstats-insecure-and-ca "exclude each other" "${url[@]}" --set volumeStats.enabled=true --set volumeStats.insecureSkipTLSVerify=true --set volumeStats.caConfigMap=ca
bad volstats-strict-no-kubelet-cidrs "networkPolicy.kubelet.cidrs" "${url[@]}" --set volumeStats.enabled=true --set networkPolicy.strict=true --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}"
bad volstats-bad-interval "interval" "${url[@]}" --set volumeStats.interval=soon
bad volstats-bad-port "port" "${url[@]}" --set volumeStats.port=0
bad volstats-unknown-key "volumeStats" "${url[@]}" --set volumeStats.nodeProxy=true
bad empty-url "externalURL"
bad blank-url "externalURL" --set 'externalURL= '
bad http-url "externalURL" --set externalURL=http://k9w.example.com
bad ftp-url "externalURL" --set externalURL=ftp://k9w.example.com
bad dotdot-path "externalURL" --set externalURL=https://a.example.com/a/../k9w
bad dot-path "path segments" --set externalURL=https://a.example.com/a/./k9w
bad query-url "externalURL" --set 'externalURL=https://a.example.com/?x=1'
bad require2fa-removed "require2FA" "${url[@]}" --set auth.require2FA=false
bad issuer-colon "totpIssuer" "${url[@]}" --set auth.totpIssuer=a:b
bad unknown-feature "features" "${url[@]}" --set features.shell=true
bad port-forward-origin-path "portForwardOrigin" "${url[@]}" --set portForwardOrigin=https://pf.example.com/x
bad port-forward-origin-http "portForwardOrigin" "${url[@]}" --set portForwardOrigin=http://pf.example.com
bad system-group "groups" "${url[@]}" --set 'auth.groups={k9w:viewer,system:masters}'
bad system-group-case "groups" "${url[@]}" --set 'auth.groups={SYSTEM:masters}'
bad comma-group "groups" "${url[@]}" --set 'auth.groups[0]=a\,b'
bad empty-groups "groups" "${url[@]}" --set 'auth.groups=null'
bad system-binding "system:masters" "${url[@]}" --set 'rbac.defaultBindings.system:masters=cluster-admin'
bad rbac-release-namespace "is the release namespace" "${url[@]}" --set 'rbac.namespaces={a,k9w}'
bad rbac-bad-namespace "namespaces" "${url[@]}" --set 'rbac.namespaces={Bad_NS}'
bad rbac-duplicate-namespace "duplicate namespace" --skip-schema-validation "${url[@]}" --set 'rbac.namespaces={a,a}'
bad replicas "replicas" "${url[@]}" --set replicas=2
bad unknown-key "additional properties" "${url[@]}" --set foo=bar
bad ingress-no-tls "TLS is required" "${url[@]}" --set ingress.enabled=true
bad ingress-http "must be https" --set externalURL=http://localhost:8080 --set ingress.enabled=true --set ingress.tls.secretName=x
bad route-no-parent "parentRefs" "${url[@]}" --set httpRoute.enabled=true
bad ai-config-no-providers "ai.config needs providers" "${url[@]}" --set ai.enabled=true --set 'ai.config.allowedGroups={k9w:admin}'
bad ai-unknown-key "additional properties" "${url[@]}" --set ai.apiKey=x
bad ai-bad-secret-name "existingSecret" "${url[@]}" --set ai.existingSecret=Bad_Name
bad ai-bad-group "allowedGroups" "${url[@]}" --set 'ai.config.allowedGroups={editor}'
bad bad-duration "sessionIdleTimeout" "${url[@]}" --set auth.sessionIdleTimeout=30min
bad ai-bad-cidr "denyCidrs" "${url[@]}" --set 'ai.denyCidrs={nope}'
bad clusters-bad-cidr "allowCidrs" "${url[@]}" --set 'clusters.allowCidrs={nope}'
bad clusters-unknown-key "additional properties" "${url[@]}" --set clusters.mode=all
bad egress-no-cidrs "cidrs" "${url[@]}" --set 'networkPolicy.egressToClusters[0].ports={6443}'
bad egress-bad-port "ports" "${url[@]}" --set 'networkPolicy.egressToClusters[0].cidrs={10.0.0.0/8}' --set 'networkPolicy.egressToClusters[0].ports={0}'
bad trust-all "trustedProxies" "${url[@]}" --set 'trustedProxies={0.0.0.0/0}'
bad bad-digest "digest" "${url[@]}" --set image.digest=latest
bad writable-root "readOnlyRootFilesystem" "${url[@]}" --set securityContext.readOnlyRootFilesystem=false
bad priv-esc "allowPrivilegeEscalation" "${url[@]}" --set securityContext.allowPrivilegeEscalation=true
bad root-user "runAsNonRoot" "${url[@]}" --set podSecurityContext.runAsNonRoot=false
bad netpol-strict-open "networkPolicy.strict" "${url[@]}" --set networkPolicy.strict=true
bad netpol-strict-ai-open "networkPolicy.ai.to" "${url[@]}" --set networkPolicy.strict=true --set ai.enabled=true --set networkPolicy.ai.enabled=true --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}"
bad add-cap "capabilities" "${url[@]}" --set 'securityContext.capabilities.add={NET_ADMIN}'
# The templates refuse the same input when schema validation is skipped.
nos=(--skip-schema-validation)
bad tpl-empty-url "externalURL is required" "${nos[@]}"
bad tpl-http-url "use https" "${nos[@]}" --set externalURL=http://k9w.example.com
bad tpl-dotdot "path segments" "${nos[@]}" --set externalURL=https://a.example.com/a/..
bad tpl-system-group "reserved by Kubernetes" "${nos[@]}" "${url[@]}" --set 'auth.groups={system:masters}'

echo "== kustomize"
for o in "$root"/deploy/kustomize/overlays/*/; do
  n="kustomize-$(basename "$o")"
  if kubectl kustomize "$o" >"$out/$n.yaml" 2>"$out/err"; then
    echo "ok    build   $n"
  else
    echo "FAIL  build   $n"
    sed 's/^/      /' "$out/err"
    fail=1
  fi
done
cp "$root/deploy/kustomize/base/install.yaml" "$out/kustomize-base.yaml"

echo "== kubeconform (Kubernetes $kube_version)"
if $KUBECONFORM -strict -summary -kubernetes-version "$kube_version" \
  -schema-location default -schema-location "$crd_schemas" "$out"/*.yaml; then
  :
else
  fail=1
fi

if [ "$fail" != 0 ]; then
  echo "helm-lint: FAILED" >&2
  exit 1
fi
echo "helm-lint: all checks passed"
