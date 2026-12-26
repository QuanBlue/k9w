#!/usr/bin/env bash
# Lints the Helm chart:
#   helm lint, helm template with several value sets, cases the schema or the
#   templates must refuse, and kubeconform on every rendered output.
# Needs helm and go (kubeconform runs through `go run`).
# KUBE_VERSION selects the Kubernetes schemas (default 1.34.0).
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
chart="$root/deploy/helm/k9w"
kube_version="${KUBE_VERSION:-1.34.0}"
# renovate: datasource=go depName=github.com/yannh/kubeconform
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

echo "== coverage audit"
python3 "$root/hack/helm-audit.py" || fail=1

echo "== render"
good defaults "${url[@]}"
good subpath --set externalURL=https://admin.example.com/a/k9w
good ingress-host --set ingress.enabled=true --set ingress.host=k9w.example.com --set ingress.tls.secretName=k9w-tls
good ingress-host-path --set ingress.enabled=true --set ingress.host=admin.example.com --set ingress.path=/a/k9w --set ingress.tls.secretName=k9w-tls
good ingress-host-and-url --set externalURL=https://admin.example.com/k9w/ --set ingress.host=admin.example.com --set ingress.path=k9w
good httproute-hostname --set httpRoute.enabled=true --set httpRoute.hostname=admin.example.com --set httpRoute.path=/m/k9w   --set 'httpRoute.parentRefs[0].name=public'
good ai-provider-apikey "${url[@]}" --set ai.enabled=true --set 'ai.config.providers[0].id=claude' --set 'ai.config.providers[0].type=anthropic' --set 'ai.config.providers[0].apiKey=sk-inline' --set 'ai.config.providers[0].models[0].id=m'
good ingress-root "${url[@]}" --set ingress.enabled=true --set ingress.className=nginx --set ingress.tls.secretName=k9w-tls
good ingress-subpath --set externalURL=https://admin.example.com/a/k9w/ --set ingress.enabled=true --set ingress.tls.secretName=k9w-tls
good httproute --set externalURL=https://admin.example.com/m/k9w --set httpRoute.enabled=true \
  --set 'httpRoute.parentRefs[0].name=public' --set 'httpRoute.parentRefs[0].namespace=gateway-system'
good features "${url[@]}" --set features.exec=true --set features.readOnly=false --set auth.totpIssuer='Acme Corp' \
  --set execIdleTimeout=5m --set 'trustedProxies={10.244.0.0/16,10.0.0.1}'
good terminal "${url[@]}" --set terminal.maxSessions=16 --set terminal.fileMaxBytes=104857600
good terminal-old-shell-cap "${url[@]}" --set maxShellsPerUser=3
good no-netpol-no-bindings "${url[@]}" --set networkPolicy.enabled=false --set rbac.createDefaultBindings=false
good netpol-strict "${url[@]}" --set networkPolicy.strict=true --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}"
good netpol-locked "${url[@]}" --set 'networkPolicy.apiServer.cidrs={172.18.0.2/32}' \
  --set 'networkPolicy.ingressFrom[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=envoy-gateway-system'
good clusters-netpol "${url[@]}" --set 'clusters.allowCidrs={10.96.0.0/12}' --set 'clusters.denyCidrs={10.9.0.0/16,192.168.0.0/16}' \
  --set 'networkPolicy.egressToClusters[0].cidrs={203.0.113.10/32,198.51.100.0/24}' --set 'networkPolicy.egressToClusters[0].ports={6443}' \
  --set 'networkPolicy.egressToClusters[1].cidrs={192.0.2.0/24}'
good ai-cidrs "${url[@]}" --set 'ai.allowCidrs={127.0.0.0/8}' --set 'ai.denyCidrs={10.244.0.0/16,10.96.0.0/12}'
good obi "${url[@]}" --set trafficMap.obi.enabled=true
good obi-options "${url[@]}" --set trafficMap.obi.enabled=true --set trafficMap.obi.port=9400 --set 'trafficMap.obi.tolerations[0].operator=Exists' --set 'trafficMap.obi.nodeSelector.trial=yes' --set "trafficMap.obi.image.digest=sha256:$(printf 'a%.0s' {1..64})"
good obi-servicemonitor "${url[@]}" --set trafficMap.obi.enabled=true --set trafficMap.obi.serviceMonitor.enabled=true --set trafficMap.obi.serviceMonitor.labels.release=prom --set trafficMap.obi.serviceMonitor.namespace=monitoring --set trafficMap.obi.serviceMonitor.interval=30s
good obi-older-values "${url[@]}" --set trafficMap.obi.enabled=true --set trafficMap.obi.serviceMonitor=null
! grep -q 'kind: ServiceMonitor$' "$out/obi.yaml" "$out/obi-older-values.yaml" || { echo "FAIL  obi: a ServiceMonitor nobody asked for"; fail=1; }
grep -A20 'kind: ServiceMonitor$' "$out/obi-servicemonitor.yaml" | grep -q 'release: prom$' || { echo "FAIL  obi-servicemonitor: labels missing"; fail=1; }
good traffic-map "${url[@]}" --set trafficMap.enabled=true --set trafficMap.source=otel
good traffic-map-obi "${url[@]}" --set trafficMap.enabled=true --set trafficMap.source=obi --set trafficMap.obi.enabled=true
good traffic-map-older-values "${url[@]}" --set trafficMap=null
grep -A1 'name: K9W_TRAFFIC_MAP$' "$out/defaults.yaml" | grep -q 'value: "false"' || { echo "FAIL  defaults: K9W_TRAFFIC_MAP is not false"; fail=1; }
! grep -q 'name: K9W_TRAFFIC_MAP_SOURCE$' "$out/defaults.yaml" || { echo "FAIL  defaults: K9W_TRAFFIC_MAP_SOURCE should be omitted for auto"; fail=1; }
grep -A1 'name: K9W_TRAFFIC_MAP$' "$out/traffic-map.yaml" | grep -q 'value: "true"' || { echo "FAIL  traffic-map: K9W_TRAFFIC_MAP missing"; fail=1; }
grep -A1 'name: K9W_TRAFFIC_MAP_SOURCE$' "$out/traffic-map.yaml" | grep -q 'value: "otel"' || { echo "FAIL  traffic-map: K9W_TRAFFIC_MAP_SOURCE is not otel"; fail=1; }
grep -A1 'name: K9W_TRAFFIC_MAP_SOURCE$' "$out/traffic-map-obi.yaml" | grep -q 'value: "obi"' || { echo "FAIL  traffic-map-obi: K9W_TRAFFIC_MAP_SOURCE is not obi"; fail=1; }
grep -A1 'name: K9W_TRAFFIC_MAP$' "$out/traffic-map-older-values.yaml" | grep -q 'value: "false"' || { echo "FAIL  traffic-map-older-values: K9W_TRAFFIC_MAP is not false"; fail=1; }
! grep -q 'name: K9W_TRAFFIC_MAP_SOURCE$' "$out/traffic-map-older-values.yaml" || { echo "FAIL  traffic-map-older-values: unexpected K9W_TRAFFIC_MAP_SOURCE"; fail=1; }
good volstats "${url[@]}" --set volumeStats.enabled=true --set volumeStats.insecureSkipTLSVerify=true --set 'networkPolicy.kubelet.cidrs={10.0.0.0/24}'
good volstats-ca "${url[@]}" --set volumeStats.enabled=true --set volumeStats.caConfigMap=kubelet-ca --set volumeStats.port=10255
good volstats-strict "${url[@]}" --set volumeStats.enabled=true --set networkPolicy.strict=true --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}" --set 'networkPolicy.kubelet.cidrs={10.0.0.0/24}'
good port-forward "${url[@]}" --set features.portForward=true
good port-forward-origin "${url[@]}" --set features.portForward=true --set portForwardOrigin=https://pf.example.com
good port-forward-origin-pre "${url[@]}" --set portForwardOrigin=https://pf.example.com
grep -A1 'name: K9W_PORT_FORWARD_ORIGIN$' "$out/port-forward-origin-pre.yaml" | grep -q 'value: "https://pf.example.com"' || { echo "FAIL  port-forward-origin-pre: K9W_PORT_FORWARD_ORIGIN missing"; fail=1; }
good host-aliases "${url[@]}" --set "hostAliases[0].ip=10.0.6.54" --set "hostAliases[0].hostnames={vm.internal,s3.internal}"
good digest "${url[@]}" --set image.digest=sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
good stream-limits "${url[@]}" --set execMaxLifetime=30m --set maxShellsPerUser=2 --set streamRecheckInterval=15s
good state-timeouts "${url[@]}" --set state.readTimeout=1m15s --set state.unreadableAfter=3m
good state-timeouts-equal "${url[@]}" --set state.readTimeout=2m --set state.unreadableAfter=120s
if grep -Eq 'name: K9W_STATE_(READ_TIMEOUT|UNREADABLE_AFTER)$' "$out/defaults.yaml" || grep -q 'name: K9W_STATE_UNREADABLE_AFTER$' "$out/state-timeouts-equal.yaml"; then
  echo "FAIL  state-timeouts: default environment variables should be omitted"; fail=1
fi
grep -A1 'name: K9W_STATE_READ_TIMEOUT$' "$out/state-timeouts.yaml" | grep -q 'value: "1m15s"' || { echo "FAIL  state-timeouts: wrong read timeout"; fail=1; }
grep -A1 'name: K9W_STATE_UNREADABLE_AFTER$' "$out/state-timeouts.yaml" | grep -q 'value: "3m"' || { echo "FAIL  state-timeouts: wrong failure window"; fail=1; }
bad host-aliases-no-name "hostnames" "${url[@]}" --set "hostAliases[0].ip=10.0.6.54"
bad terminal-sessions-high "maxSessions" "${url[@]}" --set terminal.maxSessions=33
bad terminal-file-small "fileMaxBytes" "${url[@]}" --set terminal.fileMaxBytes=1000
bad state-read-text "readTimeout" "${url[@]}" --set state.readTimeout=slow
bad state-after-text "unreadableAfter" "${url[@]}" --set state.unreadableAfter=2min
bad state-read-short "state.readTimeout" "${url[@]}" --set state.readTimeout=4999ms
bad state-read-long "state.readTimeout" "${url[@]}" --set state.readTimeout=2m1s
bad state-after-short "state.unreadableAfter" "${url[@]}" --set state.unreadableAfter=29s
bad state-after-long "state.unreadableAfter" "${url[@]}" --set state.unreadableAfter=15m1s
bad state-after-before-read "at least state.readTimeout" "${url[@]}" --set state.readTimeout=1m --set state.unreadableAfter=59s
bad shells-zero "maxShellsPerUser" "${url[@]}" --set maxShellsPerUser=0
bad lifetime-text "execMaxLifetime" "${url[@]}" --set execMaxLifetime=long
good extras "${url[@]}" --set 'extraEnv[0].name=SSL_CERT_DIR' --set 'extraEnv[0].value=/etc/corp-ca' \
  --set 'extraVolumes[0].name=corp-ca' --set 'extraVolumes[0].configMap.name=corp-ca' \
  --set 'extraVolumeMounts[0].name=corp-ca' --set 'extraVolumeMounts[0].mountPath=/etc/corp-ca' \
  --set terminationGracePeriodSeconds=90
bad extraenv-k9w "extraEnv" "${url[@]}" --set 'extraEnv[0].name=K9W_READ_ONLY' --set 'extraEnv[0].value=false'
bad extravolume-hostpath "extraVolumes" "${url[@]}" --set 'extraVolumes[0].name=h' --set 'extraVolumes[0].hostPath.path=/'
bad grace-too-short "terminationGracePeriodSeconds" "${url[@]}" --set terminationGracePeriodSeconds=5
good existing-sa "${url[@]}" --set serviceAccount.name=k9w-run --set volumeStats.enabled=true --set volumeStats.insecureSkipTLSVerify=true
bad sa-default "serviceAccount" "${url[@]}" --set serviceAccount.name=default
bad sa-annotations "does not touch an existing account" "${url[@]}" --set serviceAccount.name=k9w-run --set 'serviceAccount.annotations.a=b'
good no-limits "${url[@]}" --set resources.limits=null
good no-resources "${url[@]}" --set resources.limits=null --set resources.requests=null
bad resources-typo "resources" "${url[@]}" --set resources.limit.memory=1Gi
# The least memory k9w runs with is 128Mi, in whatever unit.
for m in 128Mi 1Gi 134217728 135M 0.5Gi; do
  good "memory-$m" "${url[@]}" --set-string "resources.limits.memory=$m"
done
i=0
for m in 127Mi 96Mi 128M 100000000 0.1Gi 64; do
  i=$((i + 1))
  bad "memory-low-$i" "below 128Mi" "${url[@]}" --set-string "resources.limits.memory=$m"
done
bad memory-low-number "below 128Mi" "${url[@]}" --set resources.limits.memory=67108864
bad resources-quantity "resources" "${url[@]}" --set resources.limits.memory=lots
good loopback-http --set externalURL=http://127.0.0.1:8080
good viewer-only "${url[@]}" --set 'auth.groups={k9w:viewer}'
good rbac-namespaces "${url[@]}" --set 'rbac.namespaces={a,b}' --set 'protectedNamespaces={vault}'
good rbac-cluster-wide "${url[@]}" --set rbac.editorClusterWide=true
good editor-secrets-none "${url[@]}" --set 'rbac.namespaces={a,b}' --set rbac.editorSecrets=none
good editor-secrets-namespaces "${url[@]}" --set 'rbac.namespaces={a,b}' --set rbac.editorSecrets=namespaces
good editor-secrets-namespaces-empty "${url[@]}" --set rbac.editorSecrets=namespaces
good editor-secrets-all "${url[@]}" --set rbac.editorSecrets=all
good editor-secrets-all-cluster-wide "${url[@]}" --set rbac.editorSecrets=all --set rbac.editorClusterWide=true
# rbac.accessNamespaces -> K9W_ACCESS_NAMESPACES env + impersonate ClusterRole, and optional rbac.accessBindings RoleBindings.
grep -A1 'name: K9W_ACCESS_NAMESPACES$' "$out/defaults.yaml" | grep -q 'value: ""' || { echo "FAIL  defaults: K9W_ACCESS_NAMESPACES missing or non-empty"; fail=1; }
! grep -q 'access-viewer\|access-editor' "$out/defaults.yaml" || { echo "FAIL  defaults: accessBindings rendered while false"; fail=1; }
good access-namespaces "${url[@]}" --set 'rbac.accessNamespaces={default,dms4,kafka-kraft}'
f="$out/access-namespaces.yaml"
grep -A1 'name: K9W_ACCESS_NAMESPACES$' "$f" | grep -q 'value: "default,dms4,kafka-kraft"' || { echo "FAIL  access-namespaces: K9W_ACCESS_NAMESPACES mismatch"; fail=1; }
grep -q '"k9w:ns:dms4:viewer"' "$f" || { echo "FAIL  access-namespaces: impersonate group missing"; fail=1; }
! grep -q 'access-viewer\|access-editor' "$f" || { echo "FAIL  access-namespaces: accessBindings rendered while false"; fail=1; }
good access-bindings "${url[@]}" --set 'rbac.accessNamespaces={team-a,team-b}' --set rbac.accessBindings=true
f="$out/access-bindings.yaml"
for ns in team-a team-b; do
  grep -q "name: \"k9w:ns:$ns:viewer\"" "$f" || { echo "FAIL  access-bindings: viewer RoleBinding missing in $ns"; fail=1; }
  grep -q "name: \"k9w:ns:$ns:editor\"" "$f" || { echo "FAIL  access-bindings: editor RoleBinding missing in $ns"; fail=1; }
done
! grep -q 'k9w-access-admin' "$f" || { echo "FAIL  access-bindings: admin RoleBinding must not be rendered"; fail=1; }
grep -q 'name: k9w-access-viewer$' "$f" && grep -q 'name: k9w-access-editor-view$' "$f" && grep -q 'name: k9w-access-editor$' "$f" || { echo "FAIL  access-bindings: expected RoleBinding names missing"; fail=1; }
good access-bindings-no-defaults "${url[@]}" --set rbac.createDefaultBindings=false --set 'rbac.accessNamespaces={team-a}' --set rbac.accessBindings=true
f="$out/access-bindings-no-defaults.yaml"
grep -q 'name: k9w-k9w-view$' "$f" && grep -q 'name: k9w-k9w-edit$' "$f" && grep -q 'name: k9w-access-viewer$' "$f" || { echo "FAIL  access-bindings-no-defaults: view/edit ClusterRoles or RoleBinding missing"; fail=1; }
bad access-bindings-release-ns "release namespace" "${url[@]}" --set 'rbac.accessNamespaces={k9w,team-a}' --set rbac.accessBindings=true
bad access-bindings-dup "duplicate namespace" "${url[@]}" --set 'rbac.accessNamespaces={team-a,team-a}' --set rbac.accessBindings=true
good access-namespaces-all-existing "${url[@]}" --set rbac.accessNamespaces=all-existing
f="$out/access-namespaces-all-existing.yaml"
grep -A1 'name: K9W_ACCESS_NAMESPACES$' "$f" | grep -q 'value: ""' || { echo "FAIL  access-namespaces-all-existing: K9W_ACCESS_NAMESPACES should be empty in helm template"; fail=1; }
! grep -q '"k9w:ns:\*' "$f" && ! grep -q '"k9w:ns:all-existing:' "$f" || { echo "FAIL  access-namespaces-all-existing: must never emit wildcard or literal all-existing group"; fail=1; }
good access-namespaces-all-existing-list "${url[@]}" --set 'rbac.accessNamespaces={all-existing,team-a}'
f="$out/access-namespaces-all-existing-list.yaml"
grep -A1 'name: K9W_ACCESS_NAMESPACES$' "$f" | grep -q 'value: "team-a"' || { echo "FAIL  access-namespaces-all-existing-list: K9W_ACCESS_NAMESPACES mismatch"; fail=1; }
grep -q '"k9w:ns:team-a:viewer"' "$f" || { echo "FAIL  access-namespaces-all-existing-list: explicit namespace group missing"; fail=1; }
! grep -q '"k9w:ns:all-existing:' "$f" || { echo "FAIL  access-namespaces-all-existing-list: literal all-existing group must not be rendered"; fail=1; }
good access-namespaces-all-existing-bindings "${url[@]}" --set rbac.accessNamespaces=all-existing --set rbac.accessBindings=true
bad access-namespaces-bad-string "values don't meet the specifications" "${url[@]}" --set rbac.accessNamespaces=not-all-existing
good persistence "${url[@]}" --set persistence.enabled=true --set persistence.size=5Gi --set persistence.storageClass=fast
good persistence-existing "${url[@]}" --set persistence.enabled=true --set persistence.existingClaim=my-data
good persistence-legacy-minimal "${url[@]}" --set persistence.enabled=true
grep -qE 'storage: "?1Gi"?' "$out/persistence-legacy-minimal.yaml" && grep -q 'ReadWriteOnce' "$out/persistence-legacy-minimal.yaml" ||
  { echo "FAIL  persistence-legacy-minimal: default PVC size/accessModes missing"; fail=1; }
good persistence-and-audit-both "${url[@]}" --set persistence.enabled=true --set audit.persistence.enabled=true
bad persistence-bad-size "size" "${url[@]}" --set persistence.enabled=true --set persistence.size=lots
# Several pods keep nothing on a volume, whatever its access mode.
bad persistence-replicas "k9w keeps nothing on a volume" "${url[@]}" --set persistence.enabled=true --set replicaCount=2
bad persistence-replicas-rwx "k9w keeps nothing on a volume" "${url[@]}" --set replicaCount=2 --set persistence.enabled=true --set 'persistence.accessModes={ReadWriteMany}'
bad audit-replicas "an audit file is for one replica" "${url[@]}" --set audit.persistence.enabled=true --set replicaCount=2
bad audit-replicas-existing "an audit file is for one replica" "${url[@]}" --set replicaCount=2 --set audit.persistence.enabled=true --set audit.persistence.existingClaim=my-audit
good replicas "${url[@]}" --set replicaCount=3
good replicas-affinity "${url[@]}" --set replicaCount=2 --set 'affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution.nodeSelectorTerms[0].matchExpressions[0].key=zone' \
  --set 'affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution.nodeSelectorTerms[0].matchExpressions[0].operator=Exists'
good audit-volume "${url[@]}" --set audit.persistence.enabled=true --set audit.persistence.size=2Gi
good audit-webhook "${url[@]}" --set audit.webhook.url=https://logs.example.com:8443/k9w --set audit.webhook.tokenSecret.name=hook \
  --set audit.webhook.tokenSecret.key=bearer --set audit.webhook.caConfigMap=hook-ca --set networkPolicy.audit.enabled=true \
  --set 'networkPolicy.audit.to[0].ipBlock.cidr=203.0.113.0/24' --set 'networkPolicy.audit.ports={8443}'
good audit-webhook-loopback "${url[@]}" --set audit.webhook.url=http://127.0.0.1:9000/in
bad audit-webhook-http "url" "${url[@]}" --set audit.webhook.url=http://logs.example.com/in
loki=(--set audit.webhook.url=http://loki-gateway.monitoring.svc/loki/api/v1/push --set audit.webhook.format=loki)
good audit-webhook-loki "${url[@]}" "${loki[@]}" --set audit.webhook.allowHTTP=true --set audit.webhook.lokiTenant=team-a --set audit.reads=all \
  --set networkPolicy.audit.enabled=true --set 'networkPolicy.audit.ports={8080}'
bad audit-webhook-http-token "in the clear" "${url[@]}" "${loki[@]}" --set audit.webhook.allowHTTP=true --set audit.webhook.tokenSecret.name=hook
bad audit-webhook-format "format" "${url[@]}" --set audit.webhook.url=https://logs.example.com/in --set audit.webhook.format=xml
bad audit-webhook-tenant "requires audit.webhook.format=loki" "${url[@]}" --set audit.webhook.url=https://logs.example.com/in --set audit.webhook.lokiTenant=a
bad audit-reads "reads" "${url[@]}" --set audit.reads=some
bad audit-webhook-query "url" "${url[@]}" --set 'audit.webhook.url=https://logs.example.com/in?token=x'
bad audit-webhook-userinfo "url" "${url[@]}" --set audit.webhook.url=https://user:pw@logs.example.com/in
bad audit-webhook-strict "networkPolicy.audit.to is empty" "${url[@]}" --set audit.webhook.url=https://logs.example.com --set networkPolicy.audit.enabled=true \
  --set networkPolicy.strict=true --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}"
bad audit-unknown-key "additional properties" "${url[@]}" --set audit.webhook.token=x
# `helm upgrade --reuse-values` from a chart that had none of these keys.
good older-values "${url[@]}" --set audit=null --set networkPolicy.audit=null --set replicaCount=null
good older-values-replicas "${url[@]}" --set audit=null --set networkPolicy.audit=null --set replicaCount=3
# The same upgrade adding the webhook: no tokenSecret, no networkPolicy.audit.ports. The egress
# rule must still name a port; a bare `- ports:` allows any port to anywhere.
good older-values-webhook "${url[@]}" --set networkPolicy.enabled=true --set audit.webhook.url=https://hook.example.com \
  --set networkPolicy.audit.enabled=true --set networkPolicy.audit.ports=null --set audit.webhook.tokenSecret=null
grep -A4 '# any address on these ports' "$out/older-values-webhook.yaml" | grep -q 'port: 443' ||
  { echo "FAIL  older-values-webhook: the audit egress rule names no port"; fail=1; }
# Scheduled backups to object storage (ADR 0017). The keys are public keys made for this script.
r1=age1ryw37z7k3nx2kc0zyd9rvunjd88mj0k5cjaujkn40wysv2ggfcasm6ue6u
r2=age1yh5j9av5g9tvhfp5ptx9tcjt3n9j69fy5vpf64gwxz4ppl5eaarsu6l75f
obs=(--set backup.objectStorage.enabled=true --set backup.objectStorage.endpoint=https://s3.eu-west-1.amazonaws.com
  --set backup.objectStorage.bucket=k9w-backups --set backup.objectStorage.region=eu-west-1 --set "backup.objectStorage.recipients={$r1,$r2}")
good obs-keys "${url[@]}" "${obs[@]}" --set backup.objectStorage.credentials.existingSecret=s3-keys \
  --set backup.objectStorage.credentials.accessKeyIdKey=AWS_ACCESS_KEY_ID --set backup.objectStorage.caConfigMap=s3-ca \
  --set backup.objectStorage.keep=30 --set 'backup.objectStorage.schedule=30 3 * * 1-5' --set backup.objectStorage.includeConversations=true
f="$out/obs-keys.yaml"
grep -A1 'name: K9W_BACKUP_RECIPIENTS' "$f" | grep -qF "value: \"$r1,$r2\"" || { echo "FAIL  obs-keys: recipients"; fail=1; }
grep -A1 'name: K9W_BACKUP_S3_CREDENTIALS_DIR' "$f" | grep -q 'value: /etc/k9w/backup/s3' || { echo "FAIL  obs-keys: credentials dir"; fail=1; }
grep -A1 'name: K9W_BACKUP_INCLUDE_CONVERSATIONS' "$f" | grep -q 'value: "true"' || { echo "FAIL  obs-keys: conversations"; fail=1; }
grep -A1 'name: K9W_BACKUP_KEEP' "$f" | grep -q 'value: "30"' || { echo "FAIL  obs-keys: keep"; fail=1; }
grep -A1 'name: K9W_BACKUP_S3_CA_FILE' "$f" | grep -q 'value: /etc/k9w/backup/ca/ca.crt' || { echo "FAIL  obs-keys: CA file"; fail=1; }
grep -A6 'secretName: s3-keys' "$f" | grep -q 'key: AWS_ACCESS_KEY_ID' || { echo "FAIL  obs-keys: the key Secret is not mounted"; fail=1; }
grep -A3 '# The object storage of the scheduled backups' "$f" | grep -q 'port: 443' || { echo "FAIL  obs-keys: no egress on 443"; fail=1; }
! grep -q 'K9W_BACKUP_S3_ROLE_ARN\|serviceAccountToken' "$f" || { echo "FAIL  obs-keys: a web identity without a role"; fail=1; }
! grep -q 'K9W_BACKUP_' "$out/defaults.yaml" || { echo "FAIL  defaults: scheduled backups are on"; fail=1; }
good obs-irsa "${url[@]}" "${obs[@]}" --set backup.objectStorage.webIdentity.roleArn=arn:aws:iam::123456789012:role/k9w-backup \
  --set networkPolicy.strict=true --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}" \
  --set 'networkPolicy.objectStorage.to[0].ipBlock.cidr=52.218.0.0/17' --set 'networkPolicy.objectStorage.stsTo[0].ipBlock.cidr=10.0.5.0/24'
f="$out/obs-irsa.yaml"
grep -A1 'name: K9W_BACKUP_S3_ROLE_ARN' "$f" | grep -q 'arn:aws:iam::123456789012:role/k9w-backup' || { echo "FAIL  obs-irsa: role"; fail=1; }
grep -A2 'serviceAccountToken:' "$f" | grep -q 'audience: sts.amazonaws.com' || { echo "FAIL  obs-irsa: no projected token"; fail=1; }
grep -A8 '# STS, for the credentials' "$f" | grep -q 'cidr: 10.0.5.0/24' || { echo "FAIL  obs-irsa: no STS egress"; fail=1; }
! grep -q 'K9W_BACKUP_S3_CREDENTIALS_DIR' "$f" || { echo "FAIL  obs-irsa: a credentials dir"; fail=1; }
# The stored AI conversations stay out of scheduled backups unless included; the old value is refused.
grep -A1 'name: K9W_BACKUP_INCLUDE_CONVERSATIONS' "$f" | grep -q 'value: "false"' || { echo "FAIL  obs-irsa: conversations included by default"; fail=1; }
bad obs-old-conversations "additional properties" "${url[@]}" "${obs[@]}" --set backup.objectStorage.conversations=true
grep -A3 '# STS, for the credentials' "$f" | grep -q 'port: 443' || { echo "FAIL  obs-irsa: STS egress not on 443"; fail=1; }
# A regional or private STS endpoint: the STS egress port comes from it.
good obs-sts-port "${url[@]}" "${obs[@]}" --set backup.objectStorage.webIdentity.roleArn=arn:aws:iam::123456789012:role/k9w-backup \
  --set backup.objectStorage.webIdentity.stsEndpoint=https://sts.internal.example:8443
grep -A4 '# STS, for the credentials' "$out/obs-sts-port.yaml" | grep -q 'port: 8443' || { echo "FAIL  obs-sts-port: STS egress not on 8443"; fail=1; }
# An in-cluster MinIO: the egress port comes from the endpoint.
good obs-minio "${url[@]}" "${obs[@]}" --set backup.objectStorage.endpoint=http://minio.minio:9000 --set backup.objectStorage.allowHTTP=true \
  --set backup.objectStorage.pathStyle=true --set backup.objectStorage.credentials.existingSecret=minio \
  --set 'networkPolicy.objectStorage.to[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=minio'
grep -A3 '# The object storage of the scheduled backups' "$out/obs-minio.yaml" | grep -q 'port: 9000' || { echo "FAIL  obs-minio: no egress on 9000"; fail=1; }
good obs-ports "${url[@]}" "${obs[@]}" --set backup.objectStorage.credentials.existingSecret=s3 --set 'networkPolicy.objectStorage.ports={8443}'
grep -A3 '# The object storage of the scheduled backups' "$out/obs-ports.yaml" | grep -q 'port: 8443' || { echo "FAIL  obs-ports: ports not used"; fail=1; }
# `helm upgrade --reuse-values` from a chart without backup or networkPolicy.objectStorage, turning it on.
good obs-older-values "${url[@]}" --set backup=null --set networkPolicy.objectStorage=null
good obs-older-values-on "${url[@]}" "${obs[@]}" --set networkPolicy.objectStorage=null --set backup.objectStorage.credentials.existingSecret=s3
grep -A3 '# The object storage of the scheduled backups' "$out/obs-older-values-on.yaml" | grep -q 'port: 443' ||
  { echo "FAIL  obs-older-values-on: the egress rule names no port"; fail=1; }
# The token for STS must never be one an API server accepts.
irsa=(--set backup.objectStorage.webIdentity.roleArn=arn:aws:iam::123456789012:role/k9w-backup)
i=0
for aud in https://kubernetes.default.svc https://kubernetes.default.svc.cluster.local kubernetes.default.svc api k3s \
  https://container.googleapis.com/v1/projects/p/locations/l/clusters/c ' '; do
  i=$((i + 1))
  bad "obs-api-audience-$i" "audience" "${url[@]}" "${obs[@]}" "${irsa[@]}" --set-string "backup.objectStorage.webIdentity.audience=$aud"
done
bad obs-declared-audience "audience" "${url[@]}" "${obs[@]}" "${irsa[@]}"   --set backup.objectStorage.webIdentity.audience=my-api --set 'backup.objectStorage.webIdentity.apiAudiences={other,my-api}'
good obs-api-audiences "${url[@]}" "${obs[@]}" "${irsa[@]}" --set 'backup.objectStorage.webIdentity.apiAudiences={my-api}'
grep -A1 'name: K9W_API_AUDIENCES' "$out/obs-api-audiences.yaml" | grep -q 'value: "my-api"' || { echo "FAIL  obs: K9W_API_AUDIENCES not set"; fail=1; }
# Rendered without a cluster (helm template) there must be no cleanup Job: applied
# by hand it would wipe a running install (hack/uninstall-e2e.sh tests the real hook).
f="$out/defaults.yaml"
if grep -qE 'uninstall-cleanup|^kind: Job$' "$f"; then echo "FAIL  uninstall: $f holds the cleanup Job"; fail=1; fi
good keep-data "${url[@]}" --set uninstall.keepData=true
bad uninstall-typo "uninstall" "${url[@]}" --set uninstall.keepdata=true
good obs-own-audience "${url[@]}" "${obs[@]}" "${irsa[@]}" --set backup.objectStorage.webIdentity.audience=minio
bad obs-no-recipients "recipients" "${url[@]}" --set backup.objectStorage.enabled=true --set backup.objectStorage.endpoint=https://s3.example.com \
  --set backup.objectStorage.bucket=b-1 --set backup.objectStorage.credentials.existingSecret=s3
bad obs-no-credentials "credentials.existingSecret" "${url[@]}" "${obs[@]}"
bad obs-both-credentials "exclude each other" "${url[@]}" "${obs[@]}" --set backup.objectStorage.credentials.existingSecret=s3 \
  --set backup.objectStorage.webIdentity.roleArn=arn:aws:iam::123456789012:role/r
bad obs-http "allowHTTP" "${url[@]}" "${obs[@]}" --set backup.objectStorage.endpoint=http://minio:9000 --set backup.objectStorage.credentials.existingSecret=s3
bad obs-no-endpoint "endpoint" "${url[@]}" "${obs[@]}" --set backup.objectStorage.endpoint= --set backup.objectStorage.credentials.existingSecret=s3
bad obs-bad-recipient "recipients" "${url[@]}" "${obs[@]}" --set 'backup.objectStorage.recipients={AGE-SECRET-KEY-1QQQ}'
bad obs-bad-bucket "bucket" "${url[@]}" "${obs[@]}" --set backup.objectStorage.bucket=Bad_Bucket
bad obs-bad-prefix "prefix" "${url[@]}" "${obs[@]}" --set backup.objectStorage.prefix=k9w
bad obs-bad-keep "keep" "${url[@]}" "${obs[@]}" --set backup.objectStorage.keep=0
bad obs-bad-schedule "schedule" "${url[@]}" "${obs[@]}" --set 'backup.objectStorage.schedule=daily'
bad obs-endpoint-userinfo "endpoint" "${url[@]}" "${obs[@]}" --set backup.objectStorage.endpoint=https://k:s@s3.example.com
bad obs-unknown-key "additional properties" "${url[@]}" --set backup.objectStorage.secretKey=x
bad obs-strict-open "networkPolicy.objectStorage.to" "${url[@]}" "${obs[@]}" --set backup.objectStorage.credentials.existingSecret=s3 \
  --set networkPolicy.strict=true --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}"
bad obs-sts-http "stsEndpoint" "${url[@]}" "${obs[@]}" --set backup.objectStorage.webIdentity.roleArn=arn:aws:iam::123456789012:role/r \
  --set backup.objectStorage.webIdentity.stsEndpoint=http://sts.example
# A CA for the STS endpoint only: its own mount and variable, never the storage's CA.
good obs-sts-ca "${url[@]}" "${obs[@]}" --set backup.objectStorage.webIdentity.roleArn=arn:aws:iam::123456789012:role/k9w-backup   --set backup.objectStorage.webIdentity.stsEndpoint=https://sts.internal.example --set backup.objectStorage.webIdentity.stsCaConfigMap=sts-ca
f="$out/obs-sts-ca.yaml"
grep -A1 'name: K9W_BACKUP_S3_STS_CA_FILE' "$f" | grep -q '/etc/k9w/backup/sts-ca/ca.crt' || { echo "FAIL  obs-sts-ca: no STS CA file"; fail=1; }
grep -A3 'name: backup-sts-ca' "$f" | grep -q 'name: sts-ca' || { echo "FAIL  obs-sts-ca: no STS CA volume"; fail=1; }
! grep -q 'K9W_BACKUP_S3_CA_FILE' "$f" || { echo "FAIL  obs-sts-ca: the storage CA is set"; fail=1; }
bad obs-sts-ca-no-role "stsCaConfigMap" "${url[@]}" "${obs[@]}" --set backup.objectStorage.credentials.existingSecret=s3 --set backup.objectStorage.webIdentity.stsCaConfigMap=sts-ca
bad obs-strict-sts-open "networkPolicy.objectStorage.stsTo" "${url[@]}" "${obs[@]}" --set backup.objectStorage.webIdentity.roleArn=arn:aws:iam::123456789012:role/r \
  --set networkPolicy.strict=true --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}" \
  --set 'networkPolicy.objectStorage.to[0].ipBlock.cidr=52.218.0.0/17'
bad replicas-zero "replicaCount" "${url[@]}" --set replicaCount=0
bad replicas-too-many "replicaCount" "${url[@]}" --set replicaCount=11
ai=(--set ai.enabled=true --set ai.existingSecret=k9w-ai-keys
  --set 'ai.config.providers[0].id=claude' --set 'ai.config.providers[0].type=anthropic'
  --set 'ai.config.providers[0].apiKeyFile=/etc/k9w/ai/keys/anthropic'
  --set 'ai.config.providers[0].models[0].id=claude-opus-5-5')
good ai "${url[@]}" "${ai[@]}"
good ai-netpol "${url[@]}" "${ai[@]}" --set networkPolicy.ai.enabled=true --set 'networkPolicy.ai.to[0].ipBlock.cidr=203.0.113.0/24'
# No ai.config: an admin sets the assistant up in the admin console.
good ai-web-only "${url[@]}" --set ai.enabled=true
# What the values configure is reachable: the ports of the sources and providers, but not in strict mode.
good netpol-configured "${url[@]}" --set metrics.clusters.default.url=http://prometheus.monitoring.svc:9091 \
  --set metrics.clusters.vm.url=https://vm.example.com:8481/select/0/prometheus --set metrics.clusters.vm.direct=true \
  --set metrics.clusters.ext.url=https://mimir.example.com:8482/prometheus \
  --set metrics.clusters.proxied.url=http://prom.mon.svc:9999 --set ai.enabled=true --set 'ai.config.providers[0].id=ollama' \
  --set 'ai.config.providers[0].type=openai-compatible' --set 'ai.config.providers[0].baseURL=http://ollama.ai:11434/v1' \
  --set 'ai.config.providers[0].models[0].id=m' --set ai.config.guard=strict --set ai.config.questionLog=off
for p in 9091 8481 8482 11434; do
  grep -q "port: $p" "$out/netpol-configured.yaml" || { echo "FAIL  netpol-configured: no egress to $p"; fail=1; }
done
! grep -q 'port: 9999' "$out/netpol-configured.yaml" || { echo "FAIL  netpol-configured: egress for a source reached through the API server"; fail=1; }
good netpol-configured-strict "${url[@]}" --set metrics.clusters.default.url=http://prometheus.monitoring.svc:9091 --set networkPolicy.strict=true \
  --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}"
! grep -q 'port: 9091' "$out/netpol-configured-strict.yaml" || { echo "FAIL  netpol-configured-strict: opened by itself"; fail=1; }
good obs-no-prefix "${url[@]}" --set backup.objectStorage.enabled=true --set backup.objectStorage.endpoint=https://s3.example.com --set backup.objectStorage.bucket=my-bucket \
  --set 'backup.objectStorage.recipients={age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p}' --set backup.objectStorage.credentials.existingSecret=s3 --set backup.objectStorage.prefix=
grep -A1 'name: K9W_BACKUP_S3_PREFIX' "$out/obs-no-prefix.yaml" | grep -q 'value: "/"' || { echo "FAIL  obs-no-prefix: the prefix is not empty"; fail=1; }
good view-nodes "${url[@]}" --set rbac.viewNodes=true
grep -A16 'name: k9w.*-view-nodes$' "$out/view-nodes.yaml" | grep -q 'name: "k9w:viewer"' || { echo "FAIL  view-nodes: viewers are not bound"; fail=1; }
! grep -q 'view-nodes' "$out/defaults.yaml" || { echo "FAIL  defaults: viewNodes is on"; fail=1; }
# Egress to the per-cluster metrics sources (AI + Right-sizing).
good rsz-metrics-egress "${url[@]}" --set rightsizing.enabled=true --set networkPolicy.metrics.enabled=true \
  --set 'networkPolicy.metrics.to[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=k9w-metrics' --set 'networkPolicy.metrics.ports={8428}'
bad rsz-metrics-strict "networkPolicy.metrics.to is empty" "${url[@]}" --set rightsizing.enabled=true --set networkPolicy.metrics.enabled=true --set networkPolicy.strict=true \
  --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}"
good rsz-off-metrics-egress "${url[@]}" --set networkPolicy.metrics.enabled=true \
  --set 'networkPolicy.metrics.to[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=k9w-metrics' --set 'networkPolicy.metrics.ports={8428}'
grep -q 'port: 8428' "$out/rsz-off-metrics-egress.yaml" || { echo "FAIL  rsz-off-metrics-egress: no egress to metrics port"; fail=1; }
bad rsz-off-metrics-strict "networkPolicy.metrics.to is empty" "${url[@]}" --set networkPolicy.metrics.enabled=true --set networkPolicy.strict=true \
  --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}"
good ai-web-only-secret "${url[@]}" --set ai.enabled=true --set ai.existingSecret=k9w-ai-keys

# Per-cluster Prometheus and VictoriaMetrics metrics sources (metrics.clusters): ConfigMap + Secret/CA mounts.
good metrics-multi-cluster "${url[@]}" \
  --set 'metrics.clusters.default.url=http://prom-primary.monitoring.svc:9090' \
  --set 'metrics.clusters.default.allowRawPromQL=true' \
  --set 'metrics.clusters.prod.url=https://vmselect.example.com/select/100:2/prometheus' \
  --set 'metrics.clusters.prod.direct=true' \
  --set 'metrics.clusters.prod.filter=cluster="prod"' \
  --set 'metrics.clusters.prod.auth.type=bearer' \
  --set 'metrics.clusters.prod.auth.secret=vm-bearer-secret' \
  --set 'metrics.clusters.prod.caConfigMap=prod-vm-ca' \
  --set 'metrics.clusters.prod.timeout=20s' \
  --set 'metrics.clusters.staging.url=http://vmsingle.staging.svc:8428' \
  --set 'metrics.clusters.staging.direct=true' \
  --set 'metrics.clusters.staging.auth.type=basic' \
  --set 'metrics.clusters.staging.auth.username=reader' \
  --set 'metrics.clusters.staging.auth.secret=' \
  --set 'metrics.secrets.staging=stg-basic-pw' \
  --set 'metrics.clusters.edge.url=https://prom.edge.svc:9090' \
  --set 'metrics.clusters.edge.direct=true' \
  --set 'metrics.clusters.edge.auth.type=bearer' \
  --set 'metrics.clusters.edge.auth.existingSecret=edge-prom-secret' \
  --set 'metrics.clusters.edge.auth.secretKey=bearer' \
  --set 'metrics.clusters.edge.insecureSkipTLSVerify=true'
f="$out/metrics-multi-cluster.yaml"
grep -A1 'name: K9W_METRICS_CONFIG$' "$f" | grep -q 'value: /etc/k9w/metrics/config.yaml' || { echo "FAIL  metrics-multi-cluster: K9W_METRICS_CONFIG missing"; fail=1; }
grep -q 'checksum/metrics-config:' "$f" && grep -q 'checksum/metrics-secrets:' "$f" || { echo "FAIL  metrics-multi-cluster: checksum annotations missing"; fail=1; }
grep -q 'name: k9w-metrics$' "$f" && grep -q 'name: k9w-metrics-secrets$' "$f" || { echo "FAIL  metrics-multi-cluster: ConfigMap or Secret missing"; fail=1; }
awk '/^  name: k9w-metrics$/,/type: Opaque/' "$f" | grep -qE 'vm-bearer-secret|stg-basic-pw' && { echo "FAIL  metrics-multi-cluster: secret leaked into ConfigMap"; fail=1; }
grep -q 'secretFile: /etc/k9w/metrics/secrets/prod' "$f" && grep -q 'secretFile: /etc/k9w/metrics/secrets/staging' "$f" || { echo "FAIL  metrics-multi-cluster: secretsDir secretFile missing"; fail=1; }
grep -q 'secretFile: /etc/k9w/metrics/secret-edge/secret' "$f" && grep -q 'secretName: edge-prom-secret$' "$f" || { echo "FAIL  metrics-multi-cluster: existingSecret mount missing"; fail=1; }
grep -q 'caFile: /etc/k9w/metrics/ca-prod/ca.crt' "$f" && grep -q 'name: prod-vm-ca$' "$f" || { echo "FAIL  metrics-multi-cluster: CA ConfigMap mount missing"; fail=1; }
grep -q 'direct: true' "$f" && grep -q 'filter: cluster="prod"' "$f" || { echo "FAIL  metrics-multi-cluster: direct or filter missing"; fail=1; }
grep -q "\"prod\": \"$(printf vm-bearer-secret | base64)\"" "$f" && grep -q "\"staging\": \"$(printf stg-basic-pw | base64)\"" "$f" || { echo "FAIL  metrics-multi-cluster: Secret keys missing"; fail=1; }
good metrics-existing-secrets "${url[@]}" \
  --set 'metrics.clusters.prod.url=https://prom.prod.example.com:9090' \
  --set 'metrics.clusters.prod.auth.type=bearer' \
  --set 'metrics.existingSecrets=my-metrics-secrets'
f="$out/metrics-existing-secrets.yaml"
grep -q 'secretName: my-metrics-secrets$' "$f" && grep -q 'mountPath: /etc/k9w/metrics/secrets$' "$f" || { echo "FAIL  metrics-existing-secrets: Secret dir not mounted"; fail=1; }
! grep -qE 'name: k9w-metrics-secrets$|checksum/metrics-secrets' "$f" || { echo "FAIL  metrics-existing-secrets: chart Secret rendered"; fail=1; }
good metrics-placeholder-no-secret "${url[@]}" \
  --set 'metrics.clusters.default.url=http://prom:9090' \
  --set 'metrics.clusters.default.auth.secret='
! grep -qE 'name: k9w-metrics-secrets$|checksum/metrics-secrets' "$out/metrics-placeholder-no-secret.yaml" || { echo "FAIL  metrics-placeholder-no-secret: Secret rendered for empty placeholder"; fail=1; }
good metrics-older-values "${url[@]}" --set metrics=null
bad metrics-url-traversal "dot segments" "${url[@]}" --set 'metrics.clusters.prod.url=http://prom.mon.svc:9090/../../secrets'
bad metrics-url-percent "percent-encoding" "${url[@]}" --set 'metrics.clusters.prod.url=http://prom.mon.svc:9090/%2e%2e/secrets'

# Upgrade from v0.1.5: ai.metrics.prometheus still works as primary cluster's source with deprecation warning.
good upgrade-015-prom-none "${url[@]}" \
  --set 'ai.metrics.prometheus.url=http://prom.monitoring.svc:9090' \
  --set 'ai.metrics.prometheus.allowRawPromQL=true'
f="$out/upgrade-015-prom-none.yaml"
grep -A1 'name: K9W_METRICS_CONFIG$' "$f" | grep -q 'value: /etc/k9w/metrics/config.yaml' || { echo "FAIL  upgrade-015-prom-none: K9W_METRICS_CONFIG missing"; fail=1; }
grep -q 'url: http://prom.monitoring.svc:9090' "$f" && grep -q 'allowRawPromQL: true' "$f" || { echo "FAIL  upgrade-015-prom-none: default metrics cluster missing"; fail=1; }
helm lint "$chart" "${url[@]}" --set 'ai.metrics.prometheus.url=http://prom.monitoring.svc:9090' >/dev/null || { echo "FAIL  upgrade-015-prom-none: helm lint failed"; fail=1; }
grep -q 'ai.metrics.prometheus is deprecated' "$chart/templates/NOTES.txt" || { echo "FAIL  upgrade-015-prom-none: missing deprecation note"; fail=1; }

good upgrade-015-prom-bearer-secret "${url[@]}" \
  --set 'ai.metrics.prometheus.url=https://prom.monitoring.svc:9090' \
  --set 'ai.metrics.prometheus.auth.type=bearer' \
  --set 'ai.metrics.prometheus.auth.existingSecret=legacy-prom-tok' \
  --set 'ai.metrics.prometheus.auth.secretKey=tok' \
  --set 'ai.metrics.prometheus.caConfigMap=legacy-prom-ca'
f="$out/upgrade-015-prom-bearer-secret.yaml"
grep -q 'secretFile: /etc/k9w/metrics/secret-default/secret' "$f" && grep -q 'secretName: legacy-prom-tok$' "$f" || { echo "FAIL  upgrade-015-prom-bearer-secret: secret mount missing"; fail=1; }
grep -q 'caFile: /etc/k9w/metrics/ca-default/ca.crt' "$f" && grep -q 'name: legacy-prom-ca$' "$f" || { echo "FAIL  upgrade-015-prom-bearer-secret: CA mount missing"; fail=1; }

good upgrade-015-prom-web-secret "${url[@]}" "${ai[@]}" \
  --set 'ai.metrics.prometheus.url=https://prom.monitoring.svc:9090' \
  --set 'ai.metrics.prometheus.auth.type=bearer' \
  --set 'ai.metrics.prometheus.caConfigMap=legacy-prom-ca'
f="$out/upgrade-015-prom-web-secret.yaml"
grep -q 'url: https://prom.monitoring.svc:9090' "$f" && grep -q 'caFile: /etc/k9w/ai/prom-ca/ca.crt' "$f" || { echo "FAIL  upgrade-015-prom-web-secret: ai-config fallback missing"; fail=1; }
bad upgrade-015-prom-web-secret-no-ai "metrics.clusters.default" "${url[@]}" \
  --set 'ai.metrics.prometheus.url=https://prom.monitoring.svc:9090' \
  --set 'ai.metrics.prometheus.auth.type=bearer'

# Upgrade from v0.1.5: metrics.clusters.default overrides legacy ai.metrics.prometheus cleanly.
good upgrade-015-prom-overridden "${url[@]}" \
  --set 'ai.metrics.prometheus.url=http://old-prom:9090' \
  --set 'metrics.clusters.default.url=http://new-prom:9090'
f="$out/upgrade-015-prom-overridden.yaml"
grep -q 'url: http://new-prom:9090' "$f" && ! grep -q 'http://old-prom:9090' "$f" || { echo "FAIL  upgrade-015-prom-overridden: new default did not win"; fail=1; }

# Upgrade from v0.1.5: networkPolicy.prometheus still renders egress and warns.
good upgrade-015-netpol-prom "${url[@]}" \
  --set 'networkPolicy.prometheus.enabled=true' \
  --set 'networkPolicy.prometheus.to[0].ipBlock.cidr=10.0.0.10/32' \
  --set 'networkPolicy.prometheus.ports={9090}'
grep -q 'cidr: 10.0.0.10/32' "$out/upgrade-015-netpol-prom.yaml" || { echo "FAIL  upgrade-015-netpol-prom: legacy prometheus egress missing"; fail=1; }
helm lint "$chart" "${url[@]}" --set 'networkPolicy.prometheus.enabled=true' >/dev/null || { echo "FAIL  upgrade-015-netpol-prom: helm lint failed"; fail=1; }
grep -q 'networkPolicy.prometheus is deprecated' "$chart/templates/NOTES.txt" || { echo "FAIL  upgrade-015-netpol-prom: missing deprecation note"; fail=1; }

# ai config without metrics block.
! grep -q 'metrics:' "$out/ai.yaml" || { echo "FAIL  ai: metrics in the config"; fail=1; }

# Persistence: a PVC (unless existingClaim), the data dir, a writable group, one pod that is replaced, not overlapped.
grep -q 'kind: PersistentVolumeClaim' "$out/persistence.yaml" || { echo "FAIL  persistence: no PVC"; fail=1; }
grep -q 'storageClassName: "fast"' "$out/persistence.yaml" || { echo "FAIL  persistence: no storageClass"; fail=1; }
grep -q 'K9W_DATA_DIR' "$out/persistence.yaml" || { echo "FAIL  persistence: no data dir"; fail=1; }
grep -q 'fsGroup: 65532' "$out/persistence.yaml" || { echo "FAIL  persistence: no fsGroup"; fail=1; }
grep -q 'type: Recreate' "$out/persistence.yaml" || { echo "FAIL  persistence: strategy is not Recreate"; fail=1; }
grep -q 'claimName: my-data' "$out/persistence-existing.yaml" || { echo "FAIL  persistence-existing: claim not mounted"; fail=1; }
! grep -q 'kind: PersistentVolumeClaim' "$out/persistence-existing.yaml" || { echo "FAIL  persistence-existing: a PVC was created"; fail=1; }
! grep -q 'K9W_DATA_DIR' "$out/defaults.yaml" || { echo "FAIL  defaults: a data dir without persistence"; fail=1; }

# k9w's own Secrets: every one is created, empty, and named in the rule that grants them
# get and update, however many replicas run. No other rule grants Secrets, unless
# history.secrets=true or alerts.certificateExpiry=true (checked below).
state=(k9w-users k9w-keys k9w-ai k9w-clusters k9w-logins k9w-activity k9w-stats k9w-user-stats k9w-ai-usage k9w-portforwards k9w-challenges k9w-prefs k9w-rightsizing k9w-alerts k9w-alertmanager k9w-settings k9w-security k9w-security-images $(printf "k9w-conv-%d " $(seq 0 15)) $(printf "k9w-history-%d " $(seq 0 7)) $(printf "k9w-events-%d " $(seq 0 7)))
names="$(printf '%s, ' "${state[@]}")"
names="resourceNames: [${names%, }]"
for r in defaults replicas ai ai-web-only port-forward; do
  f="$out/$r.yaml"
  for s in "${state[@]}"; do
    grep -q "^  name: $s$" "$f" || { echo "FAIL  $r: Secret $s missing"; fail=1; }
  done
  [ "$(grep -c '^kind: Secret$' "$f")" = "${#state[@]}" ] || { echo "FAIL  $r: not exactly ${#state[@]} Secrets"; fail=1; }
  grep -qF -- "$names" "$f" || { echo "FAIL  $r: the Role does not name exactly k9w's own Secrets"; fail=1; }
  [ "$(grep -cE 'resources: .*secrets' "$f")" = 1 ] || { echo "FAIL  $r: a second rule grants Secrets"; fail=1; }
  grep -A1 -F -- "$names" "$f" | grep -q 'verbs: \[get, update\]$' || { echo "FAIL  $r: the Secrets Role is not get, update"; fail=1; }
  ! awk '/^kind: Secret$/,/^---$/' "$f" | grep -qE '^(data|stringData):' || { echo "FAIL  $r: a Secret is not created empty"; fail=1; }
done

# Security scanning gets only its named Secret. Probe egress is separately gated.
strict_security=(--set networkPolicy.strict=true --set 'networkPolicy.apiServer.cidrs={192.0.2.10/32}' --set 'networkPolicy.ingressFrom[0].podSelector.matchLabels.app=gateway')
good security-probe "${url[@]}" --set security.enabled=true --set 'security.skipNamespaces={auth,gateway}'
good security-probe-strict "${url[@]}" "${strict_security[@]}" --set security.enabled=true --set networkPolicy.security.to[0].podSelector.matchLabels.app=shop
good security-no-probe "${url[@]}" "${strict_security[@]}" --set security.enabled=true --set security.probe.enabled=false
good security-scanner "${url[@]}" --set security.enabled=true --set security.scanner.enabled=true
good security-scanner-private "${url[@]}" --set security.enabled=true --set security.scanner.enabled=true \
  --set 'security.scanner.registrySecrets={shop-registry,auth-registry}' --set security.scanner.cache.existingClaim=shop-cache \
  --set security.scanner.proxyEnv[0].name=HTTPS_PROXY --set security.scanner.proxyEnv[0].value=https://proxy.example.com:443 \
  --set security.scanner.nodeSelector.pool=batch --set security.scanner.tolerations[0].operator=Exists
bad security-probe-strict-open "networkPolicy.security.to" "${url[@]}" "${strict_security[@]}" --set security.enabled=true
bad security-scanner-digest "digest" "${url[@]}" --set security.enabled=true --set security.scanner.enabled=true --set-string security.scanner.image.digest=
bad security-scanner-shared-account "ServiceAccount of the image scanner" "${url[@]}" --set security.enabled=true --set security.scanner.enabled=true --set serviceAccount.name=k9w-scanner
for tag in 0.69.4 0.69.5 0.69.6 v0.69.5; do
  bad "security-scanner-$tag" "tag" "${url[@]}" --set security.enabled=true --set security.scanner.enabled=true --set-string "security.scanner.image.tag=$tag"
done
! grep -qE 'name: k9w-(k9w-security|scanner)$|^    # Security probes' "$out/defaults.yaml" ||
  { echo "FAIL  defaults: active security resources or probe egress"; fail=1; }
! grep -q 'name: k9w-scanner$' "$out/security-probe.yaml" ||
  { echo "FAIL  security-probe: image scanner was installed"; fail=1; }
grep -A1 'name: K9W_SECURITY_SKIP_NAMESPACES$' "$out/security-probe.yaml" | grep -q 'value: "auth,gateway"' ||
  { echo "FAIL  security-probe: namespace exclusions were lost"; fail=1; }
grep -q '^    # Security probes' "$out/security-probe.yaml" ||
  { echo "FAIL  security-probe: probe egress is missing"; fail=1; }
grep -A5 '^    # Security probes' "$out/security-probe-strict.yaml" | grep -q 'app: shop' ||
  { echo "FAIL  security-probe-strict: probe peers were lost"; fail=1; }
! grep -q '^    # Security probes' "$out/security-no-probe.yaml" ||
  { echo "FAIL  security-no-probe: probe egress is open"; fail=1; }
role="$(awk '/# Source: k9w\/templates\/security-rbac.yaml/{p=1} /^---$/{p=0} p' "$out/security-probe.yaml")"
expected_security_rules=(
  'pods, services, serviceaccounts, configmaps, namespaces' endpointslices
  'ingresses, networkpolicies' 'httproutes, gateways'
  'deployments, statefulsets, daemonsets, replicasets' 'jobs, cronjobs'
  'roles, rolebindings, clusterroles, clusterrolebindings' vulnerabilityreports
)
for resources in "${expected_security_rules[@]}"; do
  grep -A1 -F "resources: [$resources]" <<<"$role" | grep -q 'verbs: \[get, list\]$' ||
    { echo "FAIL  security ClusterRole: expected get and list on $resources"; fail=1; }
done
[ "$(grep -c 'resources:' <<<"$role")" = "${#expected_security_rules[@]}" ] ||
  { echo "FAIL  security ClusterRole: unexpected additional permissions"; fail=1; }
f="$out/security-scanner.yaml"
grep -A1 -F 'resourceNames: [k9w-security-images]' "$f" | grep -q 'verbs: \[get, update\]$' ||
  { echo "FAIL  security-scanner: expected get and update on scanner Secret"; fail=1; }
grep -qE '^ +image: "ghcr.io/aquasecurity/trivy@sha256:[a-f0-9]{64}"$' "$f" ||
  { echo "FAIL  security-scanner: missing Trivy index pin"; fail=1; }
grep -q '^  concurrencyPolicy: Forbid$' "$f" ||
  { echo "FAIL  security-scanner: overlapping runs are allowed"; fail=1; }
grep -q 'sizeLimit: "4Gi"' "$f" ||
  { echo "FAIL  security-scanner: temporary cache has no size limit"; fail=1; }
f="$out/security-scanner-private.yaml"
grep -A2 'mountPath: /registry$' "$f" | grep -q 'readOnly: true' &&
  grep -q 'name: auth-registry' "$f" && grep -q 'claimName: shop-cache' "$f" ||
  { echo "FAIL  security-scanner-private: expected read-only registry mounts and cache claim"; fail=1; }

# Object change history: on by default, without Secrets; history.secrets=true adds one rule,
# list and watch; the whole history can be turned off.
good history-secrets "${url[@]}" --set history.secrets=true
good history-off "${url[@]}" --set history.enabled=false
good history-bounds "${url[@]}" --set history.retentionDays=7 --set history.maxVersions=10
bad history-retention "retentionDays" "${url[@]}" --set history.retentionDays=0
grep -q 'name: k9w-k9w-history$' "$out/defaults.yaml" || { echo "FAIL  defaults: no history ClusterRole"; fail=1; }
f="$out/history-secrets.yaml"
[ "$(grep -cE 'resources: .*secrets' "$f")" = 2 ] || { echo "FAIL  history-secrets: not exactly two rules grant Secrets"; fail=1; }
grep -A1 -E 'resources: \[secrets\]$' "$f" | grep -q 'verbs: \[list, watch\]$' || { echo "FAIL  history-secrets: the history rule on Secrets is not list, watch"; fail=1; }
good history-off-secrets "${url[@]}" --set history.enabled=false --set history.secrets=true
[ "$(grep -cE 'resources: .*secrets' "$out/history-off-secrets.yaml")" = 1 ] || { echo "FAIL  history-off-secrets: Secrets are granted without the history"; fail=1; }
! grep -q 'name: k9w-k9w-history$' "$out/history-off.yaml" || { echo "FAIL  history-off: the ClusterRole is rendered"; fail=1; }
grep -A1 'name: K9W_HISTORY$' "$out/history-off.yaml" | grep -q 'value: "false"' || { echo "FAIL  history-off: K9W_HISTORY"; fail=1; }
grep -A1 'name: K9W_HISTORY_RETENTION_DAYS$' "$out/history-bounds.yaml" | grep -q 'value: "7"' || { echo "FAIL  history-bounds: retention"; fail=1; }

# The accounts' UI preferences (k9w-prefs): the Secret is rendered, the Role gets and updates
# it by name, and the state guard names it (the uninstall Job reads the same list).
f="$out/defaults.yaml"
grep -q '^  name: k9w-prefs$' "$f" || { echo "FAIL  defaults: Secret k9w-prefs missing"; fail=1; }
grep -A1 -E 'resourceNames: \[.*k9w-prefs' "$f" | grep -q 'verbs: \[get, update\]$' || { echo "FAIL  defaults: no get, update on k9w-prefs"; fail=1; }
[ "$(grep -cE 'resourceNames: \[.*k9w-prefs' "$f")" -ge 2 ] || { echo "FAIL  defaults: the state guard does not name k9w-prefs"; fail=1; }

# Live runtime Admin overrides (k9w-settings): the Secret is rendered, the Role gets and updates
# it by name, and the state guard names it.
grep -q '^  name: k9w-settings$' "$f" || { echo "FAIL  defaults: Secret k9w-settings missing"; fail=1; }
grep -A1 -E 'resourceNames: \[.*k9w-settings' "$f" | grep -q 'verbs: \[get, update\]$' || { echo "FAIL  defaults: no get, update on k9w-settings"; fail=1; }
[ "$(grep -cE 'resourceNames: \[.*k9w-settings' "$f")" -ge 2 ] || { echo "FAIL  defaults: the state guard does not name k9w-settings"; fail=1; }

# The alerts receiver (alerts.receiver): off by default, with nothing of it rendered; on, it adds
# the listen address, a container and Service port, and a NetworkPolicy rule from the namespaces
# labelled k9w.io/alerts-sender=true (or alerts.receiver.from). Its state is in k9w-alertmanager.
grep -q '^  name: k9w-alertmanager$' "$f" || { echo "FAIL  defaults: Secret k9w-alertmanager missing"; fail=1; }
grep -A1 -E 'resourceNames: \[.*k9w-alertmanager' "$f" | grep -q 'verbs: \[get, update\]$' || { echo "FAIL  defaults: no get, update on k9w-alertmanager"; fail=1; }
! grep -qE 'K9W_ALERTS_LISTEN|name: alerts$|port: alerts|k9w.io/alerts-sender' "$f" || { echo "FAIL  defaults: the alerts receiver is rendered while off"; fail=1; }
good alerts-receiver "${url[@]}" --set alerts.receiver.enabled=true
f="$out/alerts-receiver.yaml"
grep -A1 'name: K9W_ALERTS_LISTEN$' "$f" | grep -q 'value: ":9094"' || { echo "FAIL  alerts-receiver: K9W_ALERTS_LISTEN"; fail=1; }
grep -B1 -A2 -E '^ +- name: alerts$' "$f" | grep -q 'containerPort: 9094' || { echo "FAIL  alerts-receiver: container port"; fail=1; }
grep -A3 -E '^    - name: alerts$' "$f" | grep -q 'port: 9094' || { echo "FAIL  alerts-receiver: Service port"; fail=1; }
awk '/^kind: NetworkPolicy$/,/^---$/' "$f" | grep -q 'port: alerts' || { echo "FAIL  alerts-receiver: NetworkPolicy port"; fail=1; }
awk '/^kind: NetworkPolicy$/,/^---$/' "$f" | grep -q 'k9w.io/alerts-sender: "true"' || { echo "FAIL  alerts-receiver: default sender selector"; fail=1; }
! grep -q 'K9W_ALERTS_INGEST_ON_MAIN' "$f" || { echo "FAIL  alerts-receiver: ingest on the main port without ingress.alertsReceiver"; fail=1; }
good alerts-receiver-from "${url[@]}" --set alerts.receiver.enabled=true --set alerts.receiver.port=9100 \
  --set 'alerts.receiver.from[0].namespaceSelector.matchLabels.team=obs'
f="$out/alerts-receiver-from.yaml"
grep -A1 'name: K9W_ALERTS_LISTEN$' "$f" | grep -q 'value: ":9100"' || { echo "FAIL  alerts-receiver-from: port"; fail=1; }
awk '/^kind: NetworkPolicy$/,/^---$/' "$f" | grep -q 'team: obs' || { echo "FAIL  alerts-receiver-from: from"; fail=1; }
! awk '/^kind: NetworkPolicy$/,/^---$/' "$f" | grep -q 'alerts-sender: "true"' || { echo "FAIL  alerts-receiver-from: default selector kept"; fail=1; }
good alerts-receiver-ingress "${url[@]}" --set alerts.receiver.enabled=true --set ingress.alertsReceiver.enabled=true
f="$out/alerts-receiver-ingress.yaml"
grep -A1 'name: K9W_ALERTS_INGEST_ON_MAIN$' "$f" | grep -q 'value: "true"' || { echo "FAIL  alerts-receiver-ingress: K9W_ALERTS_INGEST_ON_MAIN"; fail=1; }
grep -A1 'name: K9W_ALERTS_LISTEN$' "$f" | grep -q 'value: ":9094"' || { echo "FAIL  alerts-receiver-ingress: K9W_ALERTS_LISTEN"; fail=1; }
! grep -q 'name: k9w-alerts-receiver' "$f" || { echo "FAIL  alerts-receiver-ingress: a second Ingress is rendered"; fail=1; }
bad alerts-receiver-ingress-off "needs alerts.receiver.enabled" "${url[@]}" --set ingress.alertsReceiver.enabled=true
bad alerts-receiver-ingress-host "additional properties" "${url[@]}" --set alerts.receiver.enabled=true --set ingress.alertsReceiver.enabled=true \
  --set ingress.alertsReceiver.host=alerts.example.com
bad alerts-receiver-port-8080 "port" "${url[@]}" --set alerts.receiver.enabled=true --set alerts.receiver.port=8080

# Telegram alerts: off by default; tokens can come from values (token, tokens), an existing
# per-cluster Secret (existingTokensSecret), the legacy primary-only existingSecret, or the console.
# Rules on the primary cluster have a read-only ClusterRole (alerts.enabled), and Secrets are listed
# only for the certificate rule.
! grep -qE 'K9W_ALERTS|resources: \[pods, nodes\]$' "$out/defaults.yaml" || { echo "FAIL  defaults: alerts are on"; fail=1; }
! grep -q 'api.telegram.org' "$out/defaults.yaml" || { echo "FAIL  defaults: telegram egress open without alerts/to"; fail=1; }
good alerts-telegram-to "${url[@]}" --set 'networkPolicy.telegram.to[0].ipBlock.cidr=149.154.160.0/20' --set 'networkPolicy.telegram.ports={443}'
grep -q 'api.telegram.org' "$out/alerts-telegram-to.yaml" && grep -q 'cidr: 149.154.160.0/20' "$out/alerts-telegram-to.yaml" || { echo "FAIL  alerts-telegram-to: no telegram egress rule"; fail=1; }
# The console can turn the alerts on, so values other than the defaults are passed while they are off.
good alerts-off-tuned "${url[@]}" --set alerts.publicURL=https://tg.example.com --set alerts.rateLimit.questionsPerHour=99
f="$out/alerts-off-tuned.yaml"
grep -A1 'name: K9W_ALERTS_PUBLIC_URL' "$f" | grep -q 'https://tg.example.com' && grep -A1 'name: K9W_ALERTS_QUESTIONS_PER_HOUR' "$f" | grep -q '"99"' || { echo "FAIL  alerts-off-tuned: values dropped"; fail=1; }
# The primary cluster's token gives the rights the rules need, whatever the switch.
! grep -q 'K9W_ALERTS_SEND_RESOLVED' "$f" || { echo "FAIL  alerts-off-tuned: resolved messages are on by default"; fail=1; }
good alerts-send-resolved "${url[@]}" --set alerts.sendResolved=true
grep -A1 'name: K9W_ALERTS_SEND_RESOLVED$' "$out/alerts-send-resolved.yaml" | grep -q 'value: "true"' || { echo "FAIL  alerts-send-resolved: K9W_ALERTS_SEND_RESOLVED"; fail=1; }
# sendResolved of one channel: true and false both reach the ConfigMap; unset renders nothing.
tgc=alerts.telegram.clusters mmc=alerts.mattermostCompatible.clusters
cm_sr="$(helm template k9w "$chart" -n k9w "${url[@]}" --set $tgc.default.token=123456:TEST --set $tgc.default.sendResolved=true --set $mmc.default.token=T --set $mmc.default.sendResolved=false --set $mmc.prod.apiUrl=https://chat.example.com --set $mmc.prod.sendResolved=true --show-only templates/alerts-configmap.yaml)"
[ "$(grep -c '"sendResolved": true' <<<"$cm_sr")" = 2 ] && [ "$(grep -c '"sendResolved": false' <<<"$cm_sr")" = 1 ] || { echo "FAIL  alerts-channel-send-resolved: ConfigMap"; fail=1; }
cm_sr="$(helm template k9w "$chart" -n k9w "${url[@]}" --set $tgc.default.chatId=-1001234567890 --set $mmc.default.apiUrl=https://chat.example.com --show-only templates/alerts-configmap.yaml)"
! grep -q sendResolved <<<"$cm_sr" || { echo "FAIL  alerts-channel-send-resolved: rendered while unset"; fail=1; }
bad alerts-tg-send-resolved-type 'boolean' "${url[@]}" --set $tgc.default.token=123456:TEST --set-string $tgc.default.sendResolved=no
bad alerts-mm-send-resolved-type-tpl 'must be true or false' --skip-schema-validation "${url[@]}" --set $mmc.default.token=T --set-string $mmc.default.sendResolved=no
good alerts-primary-token "${url[@]}" --set alerts.telegram.token=123456:TEST
grep -q 'resources: \[pods, nodes\]' "$out/alerts-primary-token.yaml" || { echo "FAIL  alerts-primary-token: no ClusterRole"; fail=1; }
# Without a Secret or values token, tokens are set in Admin > Clusters (n): no token file/dir, no mount.
good alerts-web "${url[@]}" --set alerts.enabled=true
f="$out/alerts-web.yaml"
grep -q 'name: K9W_ALERTS$' "$f" && grep -q 'resources: \[pods, nodes\]' "$f" || { echo "FAIL  alerts-web: alerts are not on"; fail=1; }
alert_role=$(awk -v RS='---\n' '/kind: ClusterRole\n/ && /name: k9w-k9w-alerts\n/' "$f")
for resources in 'persistentvolumeclaims' 'deployments, statefulsets, daemonsets' 'jobs, cronjobs' 'horizontalpodautoscalers' 'services' 'endpointslices'; do
  grep -FA1 "resources: [$resources]" <<<"$alert_role" | grep -Fxq '    verbs: [get, list]' ||
    { echo "FAIL  alerts-web: missing read permissions for $resources"; fail=1; }
done
! grep -qE 'K9W_ALERTS_TELEGRAM_TOKEN_FILE|K9W_ALERTS_TELEGRAM_TOKENS_DIR|name: alerts-token' "$f" || { echo "FAIL  alerts-web: a token file or dir is mounted without a Secret"; fail=1; }
# Legacy existingSecret for primary cluster.
good alerts "${url[@]}" --set alerts.enabled=true --set alerts.telegram.existingSecret=tg-bot --set alerts.publicURL=https://k9w.example.com
f="$out/alerts.yaml"
grep -A1 'name: K9W_ALERTS_TELEGRAM_TOKEN_FILE$' "$f" | grep -q 'value: /etc/k9w/alerts/token/token' || { echo "FAIL  alerts: K9W_ALERTS_TELEGRAM_TOKEN_FILE missing"; fail=1; }
grep -q 'secretName: tg-bot' "$f" && grep -q 'mountPath: /etc/k9w/alerts/token$' "$f" || { echo "FAIL  alerts: the token Secret is not mounted"; fail=1; }
! grep -qE 'K9W_ALERTS_TELEGRAM_TOKENS_DIR|name: k9w-alerts-tokens' "$f" || { echo "FAIL  alerts: tokens dir mounted without tokens"; fail=1; }
grep -A1 'name: K9W_ALERTS_PUBLIC_URL' "$f" | grep -q 'https://k9w.example.com' || { echo "FAIL  alerts: no public URL"; fail=1; }
grep -q 'resources: \[pods, nodes\]' "$f" || { echo "FAIL  alerts: no ClusterRole"; fail=1; }
[ "$(grep -cE 'resources: .*secrets' "$f")" = 1 ] || { echo "FAIL  alerts: Secrets are granted without the certificate rule"; fail=1; }
# Values token (primary shorthand) creates <fullname>-alerts-tokens and mounts /etc/k9w/alerts/tokens.
good alerts-token "${url[@]}" --set alerts.enabled=true --set 'alerts.telegram.token= 123456:TEST-TOKEN '
f="$out/alerts-token.yaml"
grep -q '^  name: k9w-alerts-tokens$' "$f" || { echo "FAIL  alerts-token: Secret k9w-alerts-tokens missing"; fail=1; }
grep -q "\"default\": \"$(printf '123456:TEST-TOKEN' | base64)\"" "$f" || { echo "FAIL  alerts-token: default token not base64-encoded and trimmed"; fail=1; }
grep -q 'checksum/alerts-tokens:' "$f" || { echo "FAIL  alerts-token: checksum annotation missing"; fail=1; }
grep -A1 'name: K9W_ALERTS_TELEGRAM_TOKENS_DIR$' "$f" | grep -q 'value: /etc/k9w/alerts/tokens' || { echo "FAIL  alerts-token: K9W_ALERTS_TELEGRAM_TOKENS_DIR missing"; fail=1; }
grep -q 'mountPath: /etc/k9w/alerts/tokens$' "$f" && grep -q 'secretName: k9w-alerts-tokens$' "$f" || { echo "FAIL  alerts-token: tokens dir not mounted"; fail=1; }
! grep -q 'K9W_ALERTS_TELEGRAM_TOKEN_FILE' "$f" || { echo "FAIL  alerts-token: legacy token file set"; fail=1; }
# Per-cluster tokens map works even when alerts.enabled=false (remote clusters have separate switches).
good alerts-tokens-remote "${url[@]}" --set alerts.telegram.tokens.prod=123456:TEST-PROD --set alerts.telegram.tokens.staging=654321:TEST-STG
f="$out/alerts-tokens-remote.yaml"
grep -q '^  name: k9w-alerts-tokens$' "$f" || { echo "FAIL  alerts-tokens-remote: Secret missing"; fail=1; }
grep -q "\"prod\": \"$(printf '123456:TEST-PROD' | base64)\"" "$f" && grep -q "\"staging\": \"$(printf '654321:TEST-STG' | base64)\"" "$f" || { echo "FAIL  alerts-tokens-remote: cluster keys missing"; fail=1; }
grep -A1 'name: K9W_ALERTS_TELEGRAM_TOKENS_DIR$' "$f" | grep -q 'value: /etc/k9w/alerts/tokens' || { echo "FAIL  alerts-tokens-remote: tokens dir env missing"; fail=1; }
! grep -q 'name: K9W_ALERTS$' "$f" || { echo "FAIL  alerts-tokens-remote: primary switch enabled"; fail=1; }
! grep -q 'resources: \[pods, nodes\]' "$f" || { echo "FAIL  alerts-tokens-remote: primary ClusterRole rendered without alerts.enabled"; fail=1; }
grep -q 'port: 443' "$f" || { echo "FAIL  alerts-tokens-remote: Telegram egress missing"; fail=1; }
# Primary token shorthand + remote tokens map merge into one Secret.
good alerts-token-and-map "${url[@]}" --set alerts.telegram.token=123456:TEST-DEF --set alerts.telegram.tokens.prod=654321:TEST-PROD
f="$out/alerts-token-and-map.yaml"
grep -q "\"default\": \"$(printf '123456:TEST-DEF' | base64)\"" "$f" && grep -q "\"prod\": \"$(printf '654321:TEST-PROD' | base64)\"" "$f" || { echo "FAIL  alerts-token-and-map: merged keys missing"; fail=1; }
# existingTokensSecret mounts the existing Secret at /etc/k9w/alerts/tokens without creating a Secret, and renders primary RBAC (the Secret may hold a "default" key).
good alerts-existing-tokens "${url[@]}" --set alerts.telegram.existingTokensSecret=tg-all-clusters
f="$out/alerts-existing-tokens.yaml"
grep -A1 'name: K9W_ALERTS_TELEGRAM_TOKENS_DIR$' "$f" | grep -q 'value: /etc/k9w/alerts/tokens' || { echo "FAIL  alerts-existing-tokens: tokens dir env missing"; fail=1; }
grep -q 'secretName: tg-all-clusters$' "$f" && grep -q 'mountPath: /etc/k9w/alerts/tokens$' "$f" || { echo "FAIL  alerts-existing-tokens: existingTokensSecret not mounted"; fail=1; }
grep -q 'name: k9w-k9w-alerts$' "$f" && grep -q 'resources: \[pods, nodes\]' "$f" || { echo "FAIL  alerts-existing-tokens: primary alerts ClusterRole missing"; fail=1; }
! grep -qE 'name: k9w-alerts-tokens$|checksum/alerts-tokens' "$f" || { echo "FAIL  alerts-existing-tokens: chart Secret rendered"; fail=1; }
# Legacy existingSecret (default) + values tokens for remote clusters (no default): both mount on disjoint paths.
good alerts-mixed-existing-and-remote "${url[@]}" --set alerts.telegram.existingSecret=tg-primary --set alerts.telegram.tokens.prod=123456:TEST-PROD
f="$out/alerts-mixed-existing-and-remote.yaml"
grep -q 'mountPath: /etc/k9w/alerts/token$' "$f" && grep -q 'mountPath: /etc/k9w/alerts/tokens$' "$f" || { echo "FAIL  alerts-mixed: disjoint mounts missing"; fail=1; }
grep -q 'secretName: tg-primary$' "$f" && grep -q 'secretName: k9w-alerts-tokens$' "$f" || { echo "FAIL  alerts-mixed: both Secrets not mounted"; fail=1; }
# Legacy existingSecret + existingTokensSecret: both allowed and mount on disjoint paths.
good alerts-both-existing "${url[@]}" --set alerts.telegram.existingSecret=tg-primary --set alerts.telegram.existingTokensSecret=tg-remotes
f="$out/alerts-both-existing.yaml"
grep -q 'secretName: tg-primary$' "$f" && grep -q 'secretName: tg-remotes$' "$f" || { echo "FAIL  alerts-both-existing: both existing Secrets not mounted"; fail=1; }
# --reuse-values compatibility when alerts is null.
good alerts-older-values "${url[@]}" --set alerts=null
good alerts-certs "${url[@]}" --set alerts.enabled=true --set alerts.telegram.existingSecret=tg-bot --set alerts.certificateExpiry=true
grep -A1 -E 'resources: \[secrets\]' "$out/alerts-certs.yaml" | grep -q 'verbs: \[list\]$' || { echo "FAIL  alerts-certs: no list of Secrets"; fail=1; }
bad alerts-strict-open 'networkPolicy.telegram.to' "${url[@]}" --set alerts.enabled=true --set alerts.telegram.existingSecret=tg-bot --set networkPolicy.strict=true --set 'networkPolicy.apiServer.cidrs={10.0.0.1/32}' --set 'networkPolicy.ingressFrom[0].podSelector.matchLabels.app=ingress'
bad alerts-tokens-strict-open 'networkPolicy.telegram.to' "${url[@]}" --set alerts.telegram.tokens.prod=123456:TEST-PROD --set networkPolicy.strict=true --set 'networkPolicy.apiServer.cidrs={10.0.0.1/32}' --set 'networkPolicy.ingressFrom[0].podSelector.matchLabels.app=ingress'
# Conflicts and validation errors for alerts.telegram.* tokens.
bad alerts-token-and-default 'both set the primary' "${url[@]}" --set alerts.telegram.token=123456:TEST-A --set alerts.telegram.tokens.default=654321:TEST-B
bad alerts-existing-and-token 'exclude each other' "${url[@]}" --set alerts.telegram.existingSecret=tg-bot --set alerts.telegram.token=123456:TEST-A
bad alerts-existing-and-default 'exclude each other' "${url[@]}" --set alerts.telegram.existingSecret=tg-bot --set alerts.telegram.tokens.default=123456:TEST-A
bad alerts-existing-tokens-and-token 'exclude each other' "${url[@]}" --set alerts.telegram.existingTokensSecret=tg-all --set alerts.telegram.token=123456:TEST-A
bad alerts-existing-tokens-and-map 'exclude each other' "${url[@]}" --set alerts.telegram.existingTokensSecret=tg-all --set alerts.telegram.tokens.prod=123456:TEST-A
bad alerts-blank-token 'alerts.telegram.token is empty' "${url[@]}" --set 'alerts.telegram.token=   '
bad alerts-blank-map-token 'alerts.telegram.tokens.prod is empty' "${url[@]}" --set 'alerts.telegram.tokens.prod=   '
bad alerts-empty-map-token 'alerts.telegram.tokens.prod is empty' "${url[@]}" --set 'alerts.telegram.tokens.prod='
bad alerts-bad-cluster-id 'Prod' "${url[@]}" --set alerts.telegram.tokens.Prod=123456:TEST-A
bad alerts-bad-secret-key 'bad/id' --skip-schema-validation "${url[@]}" --set 'alerts.telegram.tokens.bad/id=123456:TEST-A'
bad alerts-bad-existing-tokens-name 'existingTokensSecret' "${url[@]}" --set alerts.telegram.existingTokensSecret=Bad_Name

# Canonical new Telegram shape (alerts.telegram.clusters + alerts.telegram.existingSecrets):
good alerts-tg-clusters "${url[@]}" --set 'alerts.telegram.clusters.default.token= 123456:TEST-DEF ' --set alerts.telegram.clusters.prod.token=654321:TEST-PROD
f="$out/alerts-tg-clusters.yaml"
grep -q '^  name: k9w-alerts-tokens$' "$f" || { echo "FAIL  alerts-tg-clusters: Secret missing"; fail=1; }
grep -q "\"default\": \"$(printf '123456:TEST-DEF' | base64)\"" "$f" && grep -q "\"prod\": \"$(printf '654321:TEST-PROD' | base64)\"" "$f" || { echo "FAIL  alerts-tg-clusters: tokens not encoded"; fail=1; }
grep -q 'resources: \[pods, nodes\]' "$f" || { echo "FAIL  alerts-tg-clusters: primary ClusterRole missing"; fail=1; }
grep -A1 'name: K9W_ALERTS_TELEGRAM_TOKENS_DIR$' "$f" | grep -q 'value: /etc/k9w/alerts/tokens' || { echo "FAIL  alerts-tg-clusters: tokens dir env missing"; fail=1; }
good alerts-tg-existing-secrets "${url[@]}" --set alerts.telegram.existingSecrets=tg-all-new
f="$out/alerts-tg-existing-secrets.yaml"
grep -q 'secretName: tg-all-new$' "$f" && grep -q 'mountPath: /etc/k9w/alerts/tokens$' "$f" || { echo "FAIL  alerts-tg-existing-secrets: Secret not mounted"; fail=1; }
grep -q 'name: k9w-k9w-alerts$' "$f" && grep -q 'resources: \[pods, nodes\]' "$f" || { echo "FAIL  alerts-tg-existing-secrets: primary alerts ClusterRole missing"; fail=1; }
! grep -qE 'name: k9w-alerts-tokens$|checksum/alerts-tokens' "$f" || { echo "FAIL  alerts-tg-existing-secrets: chart Secret rendered"; fail=1; }
good alerts-tg-per-cluster-secret "${url[@]}" --set alerts.telegram.clusters.default.token=123456:TEST-DEF --set alerts.telegram.clusters.prod.existingSecret=tg-prod-sec --set alerts.telegram.clusters.prod.secretKey=bot
f="$out/alerts-tg-per-cluster-secret.yaml"
grep -q 'projected:' "$f" && grep -q 'name: tg-prod-sec$' "$f" && grep -q 'key: bot$' "$f" && grep -q 'path: prod$' "$f" || { echo "FAIL  alerts-tg-per-cluster-secret: projected per-cluster Secret missing"; fail=1; }
# Precedence: alerts.telegram.clusters.<id> wins over legacy token/tokens/existingSecret for the same cluster.
good alerts-tg-clusters-win-legacy "${url[@]}" --set alerts.telegram.token=123456:OLD-DEF --set alerts.telegram.tokens.staging=123456:OLD-STG --set alerts.telegram.clusters.default.token=123456:NEW-DEF
f="$out/alerts-tg-clusters-win-legacy.yaml"
grep -q "\"default\": \"$(printf '123456:NEW-DEF' | base64)\"" "$f" && grep -q "\"staging\": \"$(printf '123456:OLD-STG' | base64)\"" "$f" || { echo "FAIL  alerts-tg-clusters-win-legacy: clusters.default did not win over legacy"; fail=1; }
good alerts-tg-clusters-win-legacy-secret "${url[@]}" --set alerts.telegram.existingSecret=old-tg-sec --set alerts.telegram.clusters.default.existingSecret=new-tg-sec
f="$out/alerts-tg-clusters-win-legacy-secret.yaml"
! grep -q 'K9W_ALERTS_TELEGRAM_TOKEN_FILE' "$f" && grep -q 'name: new-tg-sec$' "$f" && grep -q 'path: default$' "$f" || { echo "FAIL  alerts-tg-clusters-win-legacy-secret: clusters.default did not win over legacy existingSecret"; fail=1; }
bad alerts-tg-clusters-both-token-and-secret 'exclude each other' "${url[@]}" --set alerts.telegram.clusters.prod.token=123456:A --set alerts.telegram.clusters.prod.existingSecret=tg-prod
bad alerts-tg-clusters-secretkey-no-secret 'secretKey requires existingSecret' "${url[@]}" --set alerts.telegram.clusters.prod.token=123456:A --set alerts.telegram.clusters.prod.secretKey=k
bad alerts-tg-clusters-empty 'set token, existingSecret or chatId' "${url[@]}" --set-json 'alerts.telegram.clusters.prod={}'
bad alerts-tg-clusters-blank-token 'alerts.telegram.clusters.prod.token is empty' "${url[@]}" --set 'alerts.telegram.clusters.prod.token=   '
bad alerts-tg-existing-both-new-and-legacy 'exclude each other' "${url[@]}" --set alerts.telegram.existingSecrets=tg-new --set alerts.telegram.existingTokensSecret=tg-old
bad alerts-tg-clusters-and-existing-secrets 'exclude each other' "${url[@]}" --set alerts.telegram.clusters.prod.token=123456:A --set alerts.telegram.existingSecrets=tg-all
# Declarative Telegram chatId (negative group chat ID) goes into ConfigMap k9w-alerts-config (never tokens).
good alerts-tg-chatid "${url[@]}" --set alerts.telegram.clusters.default.chatId=-1001234567890 --set alerts.telegram.clusters.default.token=123456:TEST-TG-CHAT
f="$out/alerts-tg-chatid.yaml"
grep -q '^  name: k9w-alerts-config$' "$f" && grep -q 'checksum/alerts-config:' "$f" || { echo "FAIL  alerts-tg-chatid: ConfigMap missing"; fail=1; }
grep -A1 'name: K9W_ALERTS_CONFIG$' "$f" | grep -q 'value: /etc/k9w/alerts/config/config.json' || { echo "FAIL  alerts-tg-chatid: K9W_ALERTS_CONFIG missing"; fail=1; }
cm_tg="$(helm template k9w "$chart" -n k9w "${url[@]}" --set alerts.telegram.clusters.default.chatId=-1001234567890 --set alerts.telegram.clusters.default.token=123456:TEST-TG-CHAT --show-only templates/alerts-configmap.yaml)"
grep -q -- '-1001234567890' <<<"$cm_tg" && ! grep -qE 'TEST-TG-CHAT|"token"' <<<"$cm_tg" || { echo "FAIL  alerts-tg-chatid: ConfigMap content/secret leak"; fail=1; }
# ChatId-only entry (token via console or existingSecrets) is allowed and opens Telegram egress + primary RBAC.
good alerts-tg-chatid-only "${url[@]}" --set alerts.telegram.clusters.default.chatId=-1001234567890
f="$out/alerts-tg-chatid-only.yaml"
grep -q 'resources: \[pods, nodes\]' "$f" && grep -q 'api.telegram.org' "$f" || { echo "FAIL  alerts-tg-chatid-only: RBAC or Telegram egress missing"; fail=1; }
bad alerts-tg-chatid-positive 'chatId' "${url[@]}" --set alerts.telegram.clusters.default.chatId=12345
bad alerts-tg-chatid-zero 'chatId' "${url[@]}" --set alerts.telegram.clusters.default.chatId=0
# Send-only Telegram channel (receive: false) needs chatId and renders "receive": false; receive: true renders nothing.
cm_tg_so="$(helm template k9w "$chart" -n k9w "${url[@]}" --set alerts.telegram.clusters.default.token=123456:TEST-TG-SO --set alerts.telegram.clusters.default.chatId=-1001234567890 --set alerts.telegram.clusters.default.receive=false --show-only templates/alerts-configmap.yaml)"
grep -q '"receive": false' <<<"$cm_tg_so" && ! grep -q 'TEST-TG-SO' <<<"$cm_tg_so" || { echo "FAIL  alerts-tg-receive-off: ConfigMap receive missing or token leaked"; fail=1; }
cm_tg_rcv="$(helm template k9w "$chart" -n k9w "${url[@]}" --set alerts.telegram.clusters.default.chatId=-1001234567890 --set alerts.telegram.clusters.default.receive=true --show-only templates/alerts-configmap.yaml)"
! grep -q '"receive"' <<<"$cm_tg_rcv" || { echo "FAIL  alerts-tg-receive-on: receive: true must render nothing"; fail=1; }
bad alerts-tg-receive-no-chat 'needs chatId' "${url[@]}" --set alerts.telegram.clusters.default.token=123456:TEST-TG-SO --set alerts.telegram.clusters.default.receive=false
bad alerts-tg-receive-type 'boolean' "${url[@]}" --set alerts.telegram.clusters.default.token=123456:TEST-TG-SO --set-string alerts.telegram.clusters.default.receive=no
# Declarative Telegram display name (trimmed, max 64 chars, no control chars; name alone is not a channel).
good alerts-tg-name "${url[@]}" --set alerts.telegram.clusters.default.token=123456:TEST-TG-NAME --set 'alerts.telegram.clusters.default.name=  Ops Telegram  ' --set alerts.telegram.clusters.prod.chatId=-1001234567890 --set 'alerts.telegram.clusters.prod.name=Prod TG'
cm_tg_name="$(helm template k9w "$chart" -n k9w "${url[@]}" --set alerts.telegram.clusters.default.token=123456:TEST-TG-NAME --set 'alerts.telegram.clusters.default.name=  Ops Telegram  ' --set alerts.telegram.clusters.prod.chatId=-1001234567890 --set 'alerts.telegram.clusters.prod.name=Prod TG' --show-only templates/alerts-configmap.yaml)"
grep -q '"name": "Ops Telegram"' <<<"$cm_tg_name" && grep -q '"name": "Prod TG"' <<<"$cm_tg_name" && ! grep -q 'TEST-TG-NAME' <<<"$cm_tg_name" || { echo "FAIL  alerts-tg-name: ConfigMap name missing or token leaked"; fail=1; }
bad alerts-tg-name-only 'set token, existingSecret or chatId' "${url[@]}" --set 'alerts.telegram.clusters.prod.name=Only Name'
bad alerts-tg-name-too-long 'maxLength' "${url[@]}" --set alerts.telegram.clusters.default.token=123456:A --set "alerts.telegram.clusters.default.name=$(printf '%065d' 0)"
bad alerts-tg-name-too-long-tpl 'at most 64 characters' --skip-schema-validation "${url[@]}" --set alerts.telegram.clusters.default.token=123456:A --set "alerts.telegram.clusters.default.name=$(printf '%065d' 0)"
bad alerts-tg-name-ctrl 'control characters' --skip-schema-validation "${url[@]}" --set alerts.telegram.clusters.default.token=123456:A --set-json 'alerts.telegram.clusters.default.name="Ops\nTG"'

# Mattermost-compatible alerts: off by default; canonical per-cluster `clusters:` map + `existingSecrets`,
# ConfigMap (never tokens), Secret/projected mounts, per-bot-token rate limits, egress policy, and NOTES (never tokens).
! grep -qE 'K9W_ALERTS_MATTERMOST|K9W_ALERTS_CONFIG|alerts-mm-tokens|alerts-config|Mattermost-compatible' "$out/defaults.yaml" || { echo "FAIL  defaults: Mattermost-compatible alerts rendered when off"; fail=1; }
notes_chart="$out/notes-chart"
cp -r "$chart" "$notes_chart"
{ echo '{{- define "k9w.testNotes" -}}'; cat "$notes_chart/templates/NOTES.txt"; echo '{{- end -}}'; } > "$notes_chart/templates/_notes_test.tpl"
printf 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: notes\ndata:\n  notes: |\n{{- include "k9w.testNotes" . | nindent 4 }}\n' > "$notes_chart/templates/notes-render.yaml"
! helm template k9w "$notes_chart" -n k9w "${url[@]}" --show-only templates/notes-render.yaml | grep -q 'MATTERMOST-COMPATIBLE ALERTS' || { echo "FAIL  defaults: Mattermost NOTES shown when off"; fail=1; }
# Sub-path installs: K9W_EXTERNAL_URL and NOTES keep ingress.path / httpRoute.path.
notes_ing_sub="$(helm template k9w "$notes_chart" -n k9w --set ingress.host=a.com,ingress.path=/k9w --show-only templates/notes-render.yaml)"
grep -q 'sign in at https://a.com/k9w' <<<"$notes_ing_sub" && grep -q 'route a.com/k9w ' <<<"$notes_ing_sub" || { echo "FAIL  ingress-subpath-notes: NOTES missing https://a.com/k9w"; fail=1; }
grep -A1 'name: K9W_EXTERNAL_URL$' "$out/ingress-host-path.yaml" | grep -q 'value: "https://admin.example.com/a/k9w"' || { echo "FAIL  ingress-host-path: K9W_EXTERNAL_URL missing subpath"; fail=1; }
notes_rt_sub="$(helm template k9w "$notes_chart" -n k9w --set httpRoute.hostname=a.com,httpRoute.path=/k9w --show-only templates/notes-render.yaml)"
grep -q 'sign in at https://a.com/k9w' <<<"$notes_rt_sub" && grep -q 'route a.com/k9w ' <<<"$notes_rt_sub" || { echo "FAIL  httproute-subpath-notes: NOTES missing https://a.com/k9w"; fail=1; }
grep -A1 'name: K9W_EXTERNAL_URL$' "$out/httproute-hostname.yaml" | grep -q 'value: "https://admin.example.com/m/k9w"' || { echo "FAIL  httproute-hostname: K9W_EXTERNAL_URL missing subpath"; fail=1; }
# B-5: NOTES shows uninstall.keepData=false inside WARNINGS, port-forward for localhost trial, and UPGRADE NOTES on upgrade.
notes_local="$(helm template k9w "$notes_chart" -n k9w --set externalURL=http://localhost:8080 --show-only templates/notes-render.yaml)"
grep -q 'kubectl -n k9w port-forward svc/k9w 8080:80' <<<"$notes_local" || { echo "FAIL  local-notes: missing port-forward command"; fail=1; }
grep -q 'uninstall.keepData=false:.*PERMANENTLY DELETE' <<<"$notes_local" || { echo "FAIL  local-notes: missing prominent keepData warning"; fail=1; }
grep -q '1. Create the first admin' <<<"$notes_local" || { echo "FAIL  local-notes: missing install step 1"; fail=1; }
notes_upg="$(helm template k9w "$notes_chart" -n k9w "${url[@]}" --is-upgrade --show-only templates/notes-render.yaml)"
grep -q 'UPGRADE NOTES' <<<"$notes_upg" && ! grep -q '1. Create the first admin' <<<"$notes_upg" || { echo "FAIL  upgrade-notes: upgrade should show UPGRADE NOTES without first-install steps"; fail=1; }

# 1) Default (gateway + separate WS URL + delivery) and remote cluster (plain Mattermost, derived WS, DM-only without channelId).
good alerts-mm-clusters "${url[@]}" \
  --set alerts.mattermostCompatible.clusters.default.apiUrl=https://bot-gateway.example.com \
  --set alerts.mattermostCompatible.clusters.default.wsUrl=wss://chat.example.com/api/v4/websocket \
  --set alerts.mattermostCompatible.clusters.default.channelId=chan000000000000000alerts0 \
  --set alerts.mattermostCompatible.clusters.default.delivery=mattermost \
  --set 'alerts.mattermostCompatible.clusters.default.token= mm-tok-def ' \
  --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com \
  --set alerts.mattermostCompatible.clusters.prod.token=mm-tok-prod
f="$out/alerts-mm-clusters.yaml"
grep -q '^  name: k9w-alerts-config$' "$f" || { echo "FAIL  alerts-mm-clusters: ConfigMap missing"; fail=1; }
grep -q '^  name: k9w-alerts-mm-tokens$' "$f" || { echo "FAIL  alerts-mm-clusters: Secret missing"; fail=1; }
grep -q "\"default\": \"$(printf 'mm-tok-def' | base64)\"" "$f" && grep -q "\"prod\": \"$(printf 'mm-tok-prod' | base64)\"" "$f" || { echo "FAIL  alerts-mm-clusters: tokens not base64-encoded and trimmed"; fail=1; }
grep -q 'checksum/alerts-config:' "$f" && grep -q 'checksum/alerts-mm-tokens:' "$f" || { echo "FAIL  alerts-mm-clusters: checksum annotations missing"; fail=1; }
grep -A1 'name: K9W_ALERTS_CONFIG$' "$f" | grep -q 'value: /etc/k9w/alerts/config/config.json' || { echo "FAIL  alerts-mm-clusters: K9W_ALERTS_CONFIG missing"; fail=1; }
grep -A1 'name: K9W_ALERTS_MATTERMOST_TOKENS_DIR$' "$f" | grep -q 'value: /etc/k9w/alerts/mm-tokens' || { echo "FAIL  alerts-mm-clusters: K9W_ALERTS_MATTERMOST_TOKENS_DIR missing"; fail=1; }
grep -q 'mountPath: /etc/k9w/alerts/config$' "$f" && grep -q 'mountPath: /etc/k9w/alerts/mm-tokens$' "$f" || { echo "FAIL  alerts-mm-clusters: mounts missing"; fail=1; }
grep -A1 'name: K9W_ALERTS_MATTERMOST_REQUESTS_PER_MINUTE$' "$f" | grep -q '"60"' && grep -A1 'name: K9W_ALERTS_MATTERMOST_SUSPEND_DURATION$' "$f" | grep -q '"15m"' || { echo "FAIL  alerts-mm-clusters: default rate-limit env vars missing"; fail=1; }
grep -q 'Mattermost-compatible chat server / bot gateway' "$f" && grep -q 'port: 443' "$f" || { echo "FAIL  alerts-mm-clusters: Mattermost egress missing"; fail=1; }
grep -q 'resources: \[pods, nodes\]' "$f" || { echo "FAIL  alerts-mm-clusters: primary ClusterRole missing"; fail=1; }
# Tokens must NEVER appear in the ConfigMap!
cm_mm="$(helm template k9w "$chart" -n k9w "${url[@]}" \
  --set alerts.mattermostCompatible.clusters.default.apiUrl=https://bot-gateway.example.com \
  --set alerts.mattermostCompatible.clusters.default.wsUrl=wss://chat.example.com/api/v4/websocket \
  --set alerts.mattermostCompatible.clusters.default.channelId=chan000000000000000alerts0 \
  --set alerts.mattermostCompatible.clusters.default.token=mm-tok-def \
  --show-only templates/alerts-configmap.yaml)"
grep -q 'https://bot-gateway.example.com' <<<"$cm_mm" && grep -q 'wss://chat.example.com/api/v4/websocket' <<<"$cm_mm" && grep -q 'chan000000000000000alerts0' <<<"$cm_mm" || { echo "FAIL  alerts-mm-clusters: ConfigMap missing expected fields"; fail=1; }
! grep -qE 'mm-tok-def|"token"' <<<"$cm_mm" || { echo "FAIL  alerts-mm-clusters: bot token leaked into ConfigMap"; fail=1; }
# NOTES lists configured clusters (with derived WS and DM-only label for prod) and NEVER leaks tokens or prints deprecation for the new key.
notes_mm="$(helm template k9w "$notes_chart" -n k9w "${url[@]}" \
  --set alerts.mattermostCompatible.clusters.default.apiUrl=https://bot-gateway.example.com \
  --set alerts.mattermostCompatible.clusters.default.wsUrl=wss://chat.example.com/api/v4/websocket \
  --set alerts.mattermostCompatible.clusters.default.channelId=chan000000000000000alerts0 \
  --set alerts.mattermostCompatible.clusters.default.delivery=mattermost \
  --set alerts.mattermostCompatible.clusters.default.token=mm-tok-def \
  --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com \
  --set alerts.mattermostCompatible.clusters.prod.token=mm-tok-prod \
  --show-only templates/notes-render.yaml)"
grep -q 'MATTERMOST-COMPATIBLE ALERTS' <<<"$notes_mm" && grep -q 'default: API https://bot-gateway.example.com | WS wss://chat.example.com/api/v4/websocket | channel chan000000000000000alerts0 | delivery mattermost' <<<"$notes_mm" && grep -q 'prod: API https://chat.example.com | WS wss://chat.example.com/api/v4/websocket (derived) | channel direct messages only' <<<"$notes_mm" || { echo "FAIL  alerts-mm-clusters: Mattermost NOTES missing cluster listing"; fail=1; }
! grep -qE 'mm-tok-def|mm-tok-prod' <<<"$notes_mm" || { echo "FAIL  alerts-mm-clusters: bot token leaked in NOTES"; fail=1; }
! grep -q 'alerts.mattermost is deprecated' <<<"$notes_mm" || { echo "FAIL  alerts-mm-clusters: unexpected deprecation note for new key"; fail=1; }

# 2) Remote-only cluster does not render primary ClusterRole; token-only entry skips ConfigMap.
good alerts-mm-remote-token-only "${url[@]}" --set alerts.mattermostCompatible.clusters.prod.token=mm-tok-prod
f="$out/alerts-mm-remote-token-only.yaml"
grep -q '^  name: k9w-alerts-mm-tokens$' "$f" || { echo "FAIL  alerts-mm-remote-token-only: Secret missing"; fail=1; }
! grep -qE 'name: k9w-alerts-config$|K9W_ALERTS_CONFIG' "$f" || { echo "FAIL  alerts-mm-remote-token-only: ConfigMap rendered for token-only entry"; fail=1; }
! grep -q 'resources: \[pods, nodes\]' "$f" || { echo "FAIL  alerts-mm-remote-token-only: primary ClusterRole rendered for remote-only cluster"; fail=1; }

# 3) Per-cluster existingSecret (+ custom secretKey) projects into /etc/k9w/alerts/mm-tokens/<id> without chart Secret.
good alerts-mm-per-cluster-secret "${url[@]}" \
  --set alerts.mattermostCompatible.clusters.default.apiUrl=https://chat.example.com \
  --set alerts.mattermostCompatible.clusters.default.channelId=chan000000000000000alerts0 \
  --set alerts.mattermostCompatible.clusters.default.existingSecret=mm-primary-sec \
  --set alerts.mattermostCompatible.clusters.default.secretKey=bot-token \
  --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://bot-gateway.example.com \
  --set alerts.mattermostCompatible.clusters.prod.wsUrl=wss://chat.example.com/api/v4/websocket \
  --set alerts.mattermostCompatible.clusters.prod.existingSecret=mm-prod-sec
f="$out/alerts-mm-per-cluster-secret.yaml"
! grep -qE 'name: k9w-alerts-mm-tokens$|checksum/alerts-mm-tokens' "$f" || { echo "FAIL  alerts-mm-per-cluster-secret: chart Secret rendered"; fail=1; }
grep -q 'projected:' "$f" && grep -q 'name: mm-primary-sec$' "$f" && grep -q 'key: bot-token$' "$f" && grep -q 'path: default$' "$f" && grep -q 'name: mm-prod-sec$' "$f" && grep -q 'path: prod$' "$f" || { echo "FAIL  alerts-mm-per-cluster-secret: projected secrets missing"; fail=1; }

# 4) Top-level existingSecrets mounts directly at /etc/k9w/alerts/mm-tokens (with or without clusters config) and renders primary RBAC.
good alerts-mm-existing-secrets "${url[@]}" --set alerts.mattermostCompatible.existingSecrets=mm-all-clusters --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com --set alerts.mattermostCompatible.clusters.prod.channelId=chan000000000000000alerts2
f="$out/alerts-mm-existing-secrets.yaml"
grep -A1 'name: K9W_ALERTS_MATTERMOST_TOKENS_DIR$' "$f" | grep -q 'value: /etc/k9w/alerts/mm-tokens' || { echo "FAIL  alerts-mm-existing-secrets: tokens dir env missing"; fail=1; }
grep -q 'secretName: mm-all-clusters$' "$f" && grep -q 'mountPath: /etc/k9w/alerts/mm-tokens$' "$f" && grep -q '^  name: k9w-alerts-config$' "$f" || { echo "FAIL  alerts-mm-existing-secrets: mount or ConfigMap missing"; fail=1; }
grep -q 'name: k9w-k9w-alerts$' "$f" && grep -q 'resources: \[pods, nodes\]' "$f" || { echo "FAIL  alerts-mm-existing-secrets: primary alerts ClusterRole missing"; fail=1; }
! grep -qE 'name: k9w-alerts-mm-tokens$|checksum/alerts-mm-tokens' "$f" || { echo "FAIL  alerts-mm-existing-secrets: chart Secret rendered"; fail=1; }
good alerts-mm-existing-secrets-only "${url[@]}" --set alerts.mattermostCompatible.existingSecrets=mm-only-sec
f="$out/alerts-mm-existing-secrets-only.yaml"
grep -q 'secretName: mm-only-sec$' "$f" && grep -q 'mountPath: /etc/k9w/alerts/mm-tokens$' "$f" || { echo "FAIL  alerts-mm-existing-secrets-only: Secret not mounted"; fail=1; }
grep -q 'name: k9w-k9w-alerts$' "$f" && grep -q 'resources: \[pods, nodes\]' "$f" || { echo "FAIL  alerts-mm-existing-secrets-only: primary alerts ClusterRole missing"; fail=1; }
! grep -qE 'name: k9w-alerts-mm-tokens$|name: k9w-alerts-config$' "$f" || { echo "FAIL  alerts-mm-existing-secrets-only: unexpected Secret or ConfigMap rendered"; fail=1; }

# 5) Rate-limit tuning, NetworkPolicy, strict NetworkPolicy, and refuse/schema rules.
good alerts-mm-tuned "${url[@]}" --set alerts.mattermostCompatible.requestsPerMinute=120 --set alerts.mattermostCompatible.burst=20 --set alerts.mattermostCompatible.postsPerMinute=40 --set alerts.mattermostCompatible.editInterval=15s --set alerts.mattermostCompatible.suspendDuration=30m
f="$out/alerts-mm-tuned.yaml"
grep -A1 'name: K9W_ALERTS_MATTERMOST_REQUESTS_PER_MINUTE$' "$f" | grep -q '"120"' && grep -A1 'name: K9W_ALERTS_MATTERMOST_BURST$' "$f" | grep -q '"20"' && grep -A1 'name: K9W_ALERTS_MATTERMOST_POSTS_PER_MINUTE$' "$f" | grep -q '"40"' && grep -A1 'name: K9W_ALERTS_MATTERMOST_EDIT_INTERVAL$' "$f" | grep -q '"15s"' && grep -A1 'name: K9W_ALERTS_MATTERMOST_SUSPEND_DURATION$' "$f" | grep -q '"30m"' || { echo "FAIL  alerts-mm-tuned: tuned rate-limit env vars missing"; fail=1; }
good alerts-mm-netpol "${url[@]}" --set networkPolicy.mattermostCompatible.enabled=true --set 'networkPolicy.mattermostCompatible.to[0].ipBlock.cidr=198.51.100.0/24' --set 'networkPolicy.mattermostCompatible.ports={443,8065}'
f="$out/alerts-mm-netpol.yaml"
grep -q 'cidr: 198.51.100.0/24' "$f" && grep -q 'port: 8065' "$f" || { echo "FAIL  alerts-mm-netpol: Mattermost egress rule missing"; fail=1; }
good alerts-mm-strict "${url[@]}" --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com --set networkPolicy.strict=true --set 'networkPolicy.apiServer.cidrs={10.0.0.1/32}' --set 'networkPolicy.ingressFrom[0].podSelector.matchLabels.app=ingress' --set 'networkPolicy.mattermostCompatible.to[0].ipBlock.cidr=198.51.100.0/24'
bad alerts-mm-strict-open 'networkPolicy.mattermostCompatible.to' "${url[@]}" --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com --set networkPolicy.strict=true --set 'networkPolicy.apiServer.cidrs={10.0.0.1/32}' --set 'networkPolicy.ingressFrom[0].podSelector.matchLabels.app=ingress'
bad alerts-mm-strict-enabled-open 'networkPolicy.mattermostCompatible.to' "${url[@]}" --set networkPolicy.mattermostCompatible.enabled=true --set networkPolicy.strict=true --set 'networkPolicy.apiServer.cidrs={10.0.0.1/32}' --set 'networkPolicy.ingressFrom[0].podSelector.matchLabels.app=ingress'
bad alerts-mm-existing-and-inline 'exclude each other' "${url[@]}" --set alerts.mattermostCompatible.existingSecrets=mm-all --set alerts.mattermostCompatible.clusters.prod.token=mm-tok
bad alerts-mm-token-and-secret 'exclude each other' "${url[@]}" --set alerts.mattermostCompatible.clusters.prod.token=mm-tok --set alerts.mattermostCompatible.clusters.prod.existingSecret=mm-prod
bad alerts-mm-secretkey-no-secret 'secretKey requires existingSecret' "${url[@]}" --set alerts.mattermostCompatible.clusters.prod.token=mm-tok --set alerts.mattermostCompatible.clusters.prod.secretKey=k
bad alerts-mm-blank-token 'alerts.mattermostCompatible.clusters.prod.token is empty' "${url[@]}" --set 'alerts.mattermostCompatible.clusters.prod.token=   '
bad alerts-mm-empty-cluster 'set apiUrl, or token' "${url[@]}" --set-json 'alerts.mattermostCompatible.clusters.prod={}'
bad alerts-mm-missing-api 'apiUrl' "${url[@]}" --set alerts.mattermostCompatible.clusters.prod.channelId=chan000000000000000alerts2
bad alerts-mm-bad-api-http 'apiUrl' "${url[@]}" --set alerts.mattermostCompatible.clusters.prod.apiUrl=http://chat.example.com --set alerts.mattermostCompatible.clusters.prod.channelId=chan000000000000000alerts2
bad alerts-mm-bad-ws-scheme 'wsUrl' "${url[@]}" --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com --set alerts.mattermostCompatible.clusters.prod.wsUrl=ws://chat.example.com/api/v4/websocket --set alerts.mattermostCompatible.clusters.prod.channelId=chan000000000000000alerts2
bad alerts-mm-bad-channel 'channelId' "${url[@]}" --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com --set alerts.mattermostCompatible.clusters.prod.channelId=NOT_VALID_26
bad alerts-mm-bad-delivery 'delivery' "${url[@]}" --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com --set alerts.mattermostCompatible.clusters.prod.channelId=chan000000000000000alerts2 --set alerts.mattermostCompatible.clusters.prod.delivery=invalid
bad alerts-mm-bad-cluster-id 'Prod' "${url[@]}" --set alerts.mattermostCompatible.clusters.Prod.token=mm-tok
bad alerts-mm-bad-secret-key 'bad/id' --skip-schema-validation "${url[@]}" --set 'alerts.mattermostCompatible.clusters.bad/id.token=mm-tok'
bad alerts-mm-bad-existing-secrets-name 'existingSecrets' "${url[@]}" --set alerts.mattermostCompatible.existingSecrets=Bad_Name
bad alerts-mm-bad-rpm 'requestsPerMinute' "${url[@]}" --set alerts.mattermostCompatible.requestsPerMinute=0
bad alerts-mm-bad-burst 'burst' "${url[@]}" --set alerts.mattermostCompatible.burst=101
bad alerts-mm-bad-ppm 'postsPerMinute' "${url[@]}" --set alerts.mattermostCompatible.postsPerMinute=301
bad alerts-mm-unknown-key 'additional properties' "${url[@]}" --set alerts.mattermostCompatible.tokens.prod=mm-tok
# Declarative Mattermost-compatible display name (trimmed, max 64 chars, no control chars; name alone fails).
good alerts-mm-name "${url[@]}" --set alerts.mattermostCompatible.clusters.default.apiUrl=https://chat.example.com --set 'alerts.mattermostCompatible.clusters.default.name=  Ops MM  ' --set alerts.mattermostCompatible.clusters.prod.token=mm-tok-prod --set 'alerts.mattermostCompatible.clusters.prod.name=Prod MM'
cm_mm_name="$(helm template k9w "$chart" -n k9w "${url[@]}" --set alerts.mattermostCompatible.clusters.default.apiUrl=https://chat.example.com --set 'alerts.mattermostCompatible.clusters.default.name=  Ops MM  ' --set alerts.mattermostCompatible.clusters.prod.token=mm-tok-prod --set 'alerts.mattermostCompatible.clusters.prod.name=Prod MM' --show-only templates/alerts-configmap.yaml)"
grep -q '"name": "Ops MM"' <<<"$cm_mm_name" && grep -q '"name": "Prod MM"' <<<"$cm_mm_name" && ! grep -q 'mm-tok-prod' <<<"$cm_mm_name" || { echo "FAIL  alerts-mm-name: ConfigMap name missing or token leaked"; fail=1; }
bad alerts-mm-name-only 'set apiUrl, or token' "${url[@]}" --set 'alerts.mattermostCompatible.clusters.prod.name=Only Name'
bad alerts-mm-name-too-long 'maxLength' "${url[@]}" --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com --set "alerts.mattermostCompatible.clusters.prod.name=$(printf '%065d' 0)"
bad alerts-mm-name-too-long-tpl 'at most 64 characters' --skip-schema-validation "${url[@]}" --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com --set "alerts.mattermostCompatible.clusters.prod.name=$(printf '%065d' 0)"
bad alerts-mm-name-ctrl 'control characters' --skip-schema-validation "${url[@]}" --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com --set-json 'alerts.mattermostCompatible.clusters.prod.name="Ops\tMM"'

# 6) Deprecated aliases (alerts.mattermost & networkPolicy.mattermost): identical rendered output, deprecation NOTES, and refuse when both set.
good alerts-mm-alias-old "${url[@]}" \
  --set alerts.mattermost.clusters.default.apiUrl=https://bot-gateway.example.com \
  --set alerts.mattermost.clusters.default.wsUrl=wss://chat.example.com/api/v4/websocket \
  --set alerts.mattermost.clusters.default.channelId=chan000000000000000alerts0 \
  --set alerts.mattermost.clusters.default.delivery=mattermost \
  --set 'alerts.mattermost.clusters.default.name=Primary MM' \
  --set alerts.mattermost.clusters.default.token=mm-tok-def \
  --set alerts.mattermost.clusters.prod.apiUrl=https://chat.example.com \
  --set alerts.mattermost.clusters.prod.existingSecret=mm-prod-sec \
  --set alerts.mattermost.clusters.prod.secretKey=bot-key \
  --set alerts.mattermost.requestsPerMinute=90 \
  --set alerts.mattermost.burst=15 \
  --set alerts.mattermost.postsPerMinute=30 \
  --set alerts.mattermost.editInterval=12s \
  --set alerts.mattermost.suspendDuration=20m
good alerts-mm-alias-new "${url[@]}" \
  --set alerts.mattermostCompatible.clusters.default.apiUrl=https://bot-gateway.example.com \
  --set alerts.mattermostCompatible.clusters.default.wsUrl=wss://chat.example.com/api/v4/websocket \
  --set alerts.mattermostCompatible.clusters.default.channelId=chan000000000000000alerts0 \
  --set alerts.mattermostCompatible.clusters.default.delivery=mattermost \
  --set 'alerts.mattermostCompatible.clusters.default.name=Primary MM' \
  --set alerts.mattermostCompatible.clusters.default.token=mm-tok-def \
  --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com \
  --set alerts.mattermostCompatible.clusters.prod.existingSecret=mm-prod-sec \
  --set alerts.mattermostCompatible.clusters.prod.secretKey=bot-key \
  --set alerts.mattermostCompatible.requestsPerMinute=90 \
  --set alerts.mattermostCompatible.burst=15 \
  --set alerts.mattermostCompatible.postsPerMinute=30 \
  --set alerts.mattermostCompatible.editInterval=12s \
  --set alerts.mattermostCompatible.suspendDuration=20m
if diff -u "$out/alerts-mm-alias-old.yaml" "$out/alerts-mm-alias-new.yaml" >"$out/alerts-mm-alias.diff"; then
  echo "ok    diff    alerts.mattermost == alerts.mattermostCompatible"
else
  echo "FAIL  diff    alerts.mattermost != alerts.mattermostCompatible"
  sed 's/^/      /' "$out/alerts-mm-alias.diff"
  fail=1
fi
# Also verify existingSecrets in a shared namespace (objects protection) renders identically.
helm template prom "$chart" -n monitoring "${url[@]}" --set alerts.mattermost.existingSecrets=mm-shared-sec --set alerts.mattermost.clusters.prod.existingSecret=mm-prod-sec >"$out/alerts-mm-shared-old.yaml"
helm template prom "$chart" -n monitoring "${url[@]}" --set alerts.mattermostCompatible.existingSecrets=mm-shared-sec --set alerts.mattermostCompatible.clusters.prod.existingSecret=mm-prod-sec >"$out/alerts-mm-shared-new.yaml"
if diff -u "$out/alerts-mm-shared-old.yaml" "$out/alerts-mm-shared-new.yaml" >"$out/alerts-mm-shared.diff"; then
  echo "ok    diff    alerts.mattermost (shared ns) == alerts.mattermostCompatible"
else
  echo "FAIL  diff    alerts.mattermost (shared ns) != alerts.mattermostCompatible"
  sed 's/^/      /' "$out/alerts-mm-shared.diff"
  fail=1
fi
# NOTES prints deprecation hint when alerts.mattermost is used.
notes_mm_old="$(helm template k9w "$notes_chart" -n k9w "${url[@]}" --set alerts.mattermost.clusters.default.apiUrl=https://chat.example.com --show-only templates/notes-render.yaml)"
grep -q 'alerts.mattermost is deprecated; migrate to alerts.mattermostCompatible.' <<<"$notes_mm_old" || { echo "FAIL  alerts-mm-alias-old: deprecation hint missing in NOTES"; fail=1; }

good netpol-mm-alias-old "${url[@]}" \
  --set networkPolicy.strict=true --set 'networkPolicy.apiServer.cidrs={10.0.0.1/32}' \
  --set 'networkPolicy.ingressFrom[0].podSelector.matchLabels.app=ingress' \
  --set networkPolicy.mattermost.enabled=true \
  --set 'networkPolicy.mattermost.to[0].ipBlock.cidr=198.51.100.0/24' \
  --set 'networkPolicy.mattermost.ports={443,8065}'
good netpol-mm-alias-new "${url[@]}" \
  --set networkPolicy.strict=true --set 'networkPolicy.apiServer.cidrs={10.0.0.1/32}' \
  --set 'networkPolicy.ingressFrom[0].podSelector.matchLabels.app=ingress' \
  --set networkPolicy.mattermostCompatible.enabled=true \
  --set 'networkPolicy.mattermostCompatible.to[0].ipBlock.cidr=198.51.100.0/24' \
  --set 'networkPolicy.mattermostCompatible.ports={443,8065}'
if diff -u "$out/netpol-mm-alias-old.yaml" "$out/netpol-mm-alias-new.yaml" >"$out/netpol-mm-alias.diff"; then
  echo "ok    diff    networkPolicy.mattermost == networkPolicy.mattermostCompatible"
else
  echo "FAIL  diff    networkPolicy.mattermost != networkPolicy.mattermostCompatible"
  sed 's/^/      /' "$out/netpol-mm-alias.diff"
  fail=1
fi
notes_np_old="$(helm template k9w "$notes_chart" -n k9w "${url[@]}" --set networkPolicy.mattermost.enabled=true --show-only templates/notes-render.yaml)"
grep -q 'networkPolicy.mattermost is deprecated; migrate to networkPolicy.mattermostCompatible.' <<<"$notes_np_old" || { echo "FAIL  netpol-mm-alias-old: deprecation hint missing in NOTES"; fail=1; }
notes_np_new="$(helm template k9w "$notes_chart" -n k9w "${url[@]}" --set networkPolicy.mattermostCompatible.enabled=true --show-only templates/notes-render.yaml)"
! grep -q 'networkPolicy.mattermost is deprecated' <<<"$notes_np_new" || { echo "FAIL  netpol-mm-alias-new: unexpected deprecation hint in NOTES"; fail=1; }

bad alerts-mm-both-clusters 'alerts.mattermost and alerts.mattermostCompatible' "${url[@]}" \
  --set alerts.mattermost.clusters.default.apiUrl=https://a.example.com \
  --set alerts.mattermostCompatible.clusters.default.apiUrl=https://b.example.com
bad alerts-mm-both-existing-and-cluster 'alerts.mattermost and alerts.mattermostCompatible' "${url[@]}" \
  --set alerts.mattermost.existingSecrets=mm-old \
  --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com
bad alerts-mm-both-ratelimits 'alerts.mattermost and alerts.mattermostCompatible' "${url[@]}" \
  --set alerts.mattermost.requestsPerMinute=120 \
  --set alerts.mattermostCompatible.burst=20
bad netpol-mm-both-enabled 'networkPolicy.mattermost and networkPolicy.mattermostCompatible' "${url[@]}" \
  --set networkPolicy.mattermost.enabled=true \
  --set networkPolicy.mattermostCompatible.enabled=true
bad netpol-mm-both-to 'networkPolicy.mattermost and networkPolicy.mattermostCompatible' "${url[@]}" \
  --set 'networkPolicy.mattermost.to[0].ipBlock.cidr=198.51.100.0/24' \
  --set 'networkPolicy.mattermostCompatible.to[0].ipBlock.cidr=203.0.113.0/24'
bad netpol-mm-both-ports 'networkPolicy.mattermost and networkPolicy.mattermostCompatible' "${url[@]}" \
  --set networkPolicy.mattermost.enabled=true \
  --set 'networkPolicy.mattermostCompatible.ports={8065}'
bad netpol-mm-both-netpol-off 'networkPolicy.mattermost and networkPolicy.mattermostCompatible' "${url[@]}" \
  --set networkPolicy.enabled=false \
  --set networkPolicy.mattermost.enabled=true \
  --set networkPolicy.mattermostCompatible.enabled=true
bad metrics-vm-select-url 'without /select/...' "${url[@]}" --set 'metrics.clusters.default.kind=victoriametrics-cluster' --set 'metrics.clusters.default.url=http://vm:8481/select/0/prometheus'
bad metrics-tenant-on-prom 'victoriametrics-cluster' "${url[@]}" --set 'metrics.clusters.default.kind=prometheus' --set 'metrics.clusters.default.url=http://prom:9090' --set-string 'metrics.clusters.default.tenant=1'
bad metrics-ca-and-insecure 'exclude each other' "${url[@]}" --set 'metrics.clusters.default.url=https://prom:9090' --set 'metrics.clusters.default.caConfigMap=ca' --set 'metrics.clusters.default.insecureSkipTLSVerify=true'
bad metrics-basic-no-user 'auth.username' "${url[@]}" --set 'metrics.clusters.default.url=http://prom:9090' --set 'metrics.clusters.default.auth.type=basic' --set 'metrics.clusters.default.auth.secret=pw'
bad metrics-bearer-no-secret 'needs auth.secret' "${url[@]}" --set 'metrics.clusters.default.url=http://prom:9090' --set 'metrics.clusters.default.auth.type=bearer'
bad metrics-secret-twice 'secret is set twice' "${url[@]}" --set 'metrics.clusters.default.url=http://prom:9090' --set 'metrics.clusters.default.auth.type=bearer' --set 'metrics.clusters.default.auth.secret=a' --set 'metrics.secrets.default=b'
bad metrics-secrets-and-existing 'exclude each other' "${url[@]}" --set 'metrics.clusters.default.url=http://prom:9090' --set 'metrics.clusters.default.auth.type=bearer' --set 'metrics.secrets.default=a' --set 'metrics.existingSecrets=sec'
bad metrics-secrets-no-cluster 'no cluster' "${url[@]}" --set 'metrics.secrets.default=a'
bad metrics-bad-cluster-id 'Prod' "${url[@]}" --set 'metrics.clusters.Prod.url=http://prom:9090'

# Without a cluster the Secrets are plain objects: no hooks (GitOps tools map pre-install
# to a hook that deletes before it creates), and the admission policy keeps them.
for f in "$out/defaults.yaml"; do
  ! grep -q 'helm.sh/hook' "$f" || { echo "FAIL  $(basename "$f"): a hook without a cluster"; fail=1; }
  [ "$(grep -c '^kind: ValidatingAdmissionPolicy$' "$f")" = 1 ] && [ "$(grep -c '^kind: ValidatingAdmissionPolicyBinding$' "$f")" = 1 ] ||
    { echo "FAIL  $(basename "$f"): no state guard"; fail=1; }
  grep -qF -- "        resourceNames: [$(printf '%s, ' "${state[@]}" | sed 's/, $//')]" "$f" ||
    { echo "FAIL  $(basename "$f"): the state guard does not name exactly k9w's own Secrets"; fail=1; }
done
good no-state-guard "${url[@]}" --set stateGuard.enabled=false
good state-guard-old-kube "${url[@]}" --kube-version 1.29.0
for r in no-state-guard state-guard-old-kube; do
  ! grep -q 'ValidatingAdmissionPolicy' "$out/$r.yaml" || { echo "FAIL  $r: the state guard was rendered"; fail=1; }
done

# Deployment knobs: PodDisruptionBudget, strategy, spread, startup probe, DNS egress ports.
good knobs "${url[@]}" --set replicaCount=3 --set podDisruptionBudget.maxUnavailable=1   --set 'topologySpreadConstraints[0].maxSkew=1' --set 'topologySpreadConstraints[0].topologyKey=zone'   --set 'topologySpreadConstraints[0].whenUnsatisfiable=ScheduleAnyway' --set strategy.type=RollingUpdate   --set strategy.rollingUpdate.maxSurge=2 --set 'networkPolicy.dns.ports={5353}' --set startupProbe.enabled=false
f="$out/knobs.yaml"
grep -q '  maxUnavailable: 1$' "$f" && ! grep -q 'minAvailable' "$f" || { echo "FAIL  knobs: PodDisruptionBudget"; fail=1; }
grep -A5 'topologySpreadConstraints:' "$f" | grep -q 'app.kubernetes.io/instance: k9w' || { echo "FAIL  knobs: the spread constraint has no selector"; fail=1; }
grep -q 'maxSurge: 2' "$f" || { echo "FAIL  knobs: strategy"; fail=1; }
grep -q 'port: 5353' "$f" && ! grep -qE 'port: 53$' "$f" || { echo "FAIL  knobs: DNS ports"; fail=1; }
! grep -q 'startupProbe' "$f" || { echo "FAIL  knobs: the startup probe stayed"; fail=1; }
grep -q 'startupProbe' "$out/defaults.yaml" || { echo "FAIL  defaults: no startup probe"; fail=1; }
grep -qE 'port: 53$' "$out/defaults.yaml" || { echo "FAIL  defaults: no DNS egress"; fail=1; }
good no-pdb "${url[@]}" --set replicaCount=2 --set podDisruptionBudget.enabled=false
! grep -q 'kind: PodDisruptionBudget' "$out/no-pdb.yaml" || { echo "FAIL  no-pdb: rendered"; fail=1; }
good older-values-knobs "${url[@]}" --set stateGuard=null --set podDisruptionBudget=null --set strategy=null   --set topologySpreadConstraints=null --set startupProbe=null --set networkPolicy.dns.ports=null --set replicaCount=2
f="$out/older-values-knobs.yaml"
grep -q 'minAvailable: 1' "$f" && grep -q 'startupProbe' "$f" && grep -qE 'port: 53$' "$f" && grep -q '^kind: ValidatingAdmissionPolicy$' "$f" ||
  { echo "FAIL  older-values-knobs: a default is lost without the key"; fail=1; }
bad pdb-both "not both" "${url[@]}" --set replicaCount=2 --set podDisruptionBudget.minAvailable=1 --set podDisruptionBudget.maxUnavailable=1
bad rolling-one-replica "needs replicaCount above 1" "${url[@]}" --set strategy.type=RollingUpdate
bad strategy-no-type "strategy" "${url[@]}" --set strategy.rollingUpdate.maxSurge=2
bad spread-incomplete "topologyKey" "${url[@]}" --set 'topologySpreadConstraints[0].maxSkew=1'
bad root-container-user "runAsUser" "${url[@]}" --set securityContext.runAsUser=0
bad root-pod-user "runAsUser" "${url[@]}" --set podSecurityContext.runAsUser=0
# A mistyped age recipient passes the pattern and fails the checksum.
bad obs-recipient-checksum "bad checksum" "${url[@]}" "${obs[@]}" --set backup.objectStorage.credentials.existingSecret=s3   --set "backup.objectStorage.recipients={$r1,${r2/9j6/9j7}}"

# One replica: nothing of the several-replica set-up is rendered.
for pat in 'K9W_REPLICAS' 'PodDisruptionBudget' 'sessionAffinity' 'podAntiAffinity' 'RollingUpdate' 'K9W_AUDIT'; do
  if grep -v '^ *#' "$out/defaults.yaml" | grep -q "$pat"; then
    echo "FAIL  defaults: '$pat' was rendered"
    fail=1
  fi
done
grep -q 'type: Recreate' "$out/defaults.yaml" || { echo "FAIL  defaults: strategy is not Recreate"; fail=1; }
grep -q 'replicas: 1$' "$out/defaults.yaml" || { echo "FAIL  defaults: not one replica"; fail=1; }

# Several replicas: rolled one by one, told how many they are, kept apart, protected from
# drains, a client kept on one pod, and nothing on a volume.
f="$out/replicas.yaml"
grep -q 'replicas: 3$' "$f" || { echo "FAIL  replicas: not three"; fail=1; }
grep -q 'type: RollingUpdate' "$f" && ! grep -q 'type: Recreate' "$f" || { echo "FAIL  replicas: strategy is not RollingUpdate"; fail=1; }
grep -A1 'name: K9W_REPLICAS' "$f" | grep -q 'value: "3"' || { echo "FAIL  replicas: K9W_REPLICAS is not 3"; fail=1; }
grep -A3 'name: POD_NAME$' "$f" | grep -q 'fieldPath: metadata.name' || { echo "FAIL  replicas: POD_NAME is not the pod name"; fail=1; }
grep -A4 'kind: PodDisruptionBudget' "$f" >/dev/null && grep -q 'minAvailable: 1' "$f" || { echo "FAIL  replicas: no PodDisruptionBudget"; fail=1; }
grep -q 'preferredDuringSchedulingIgnoredDuringExecution' "$f" || { echo "FAIL  replicas: no anti-affinity"; fail=1; }
grep -q 'sessionAffinity: ClientIP' "$f" || { echo "FAIL  replicas: no sessionAffinity"; fail=1; }
! grep -v '^ *#' "$f" | grep -qE 'PersistentVolumeClaim|K9W_DATA_DIR|K9W_AUDIT_FILE' || { echo "FAIL  replicas: something is kept on a volume"; fail=1; }
# The two renders differ in no permission.
if [ "$(grep -cE '^ +(- apiGroups|resources|verbs):' "$f")" != "$(grep -cE '^ +(- apiGroups|resources|verbs):' "$out/defaults.yaml")" ]; then
  echo "FAIL  replicas: more permissions than the default renders"
  fail=1
fi
! grep -q 'podAntiAffinity' "$out/replicas-affinity.yaml" || { echo "FAIL  replicas-affinity: the default affinity replaced the given one"; fail=1; }
grep -q 'nodeAffinity' "$out/replicas-affinity.yaml" || { echo "FAIL  replicas-affinity: the given affinity is missing"; fail=1; }

# The audit volume: its own PVC and mount, writable, and the file k9w writes.
f="$out/audit-volume.yaml"
grep -A1 'name: K9W_AUDIT_FILE' "$f" | grep -q 'value: /var/lib/k9w-audit/audit.jsonl' || { echo "FAIL  audit-volume: K9W_AUDIT_FILE"; fail=1; }
grep -q 'name: k9w-audit$' "$f" && grep -q 'mountPath: /var/lib/k9w-audit' "$f" || { echo "FAIL  audit-volume: no volume"; fail=1; }
grep -q 'fsGroup: 65532' "$f" || { echo "FAIL  audit-volume: no fsGroup"; fail=1; }
grep -q 'type: Recreate' "$f" || { echo "FAIL  audit-volume: strategy is not Recreate"; fail=1; }
! grep -q 'K9W_DATA_DIR' "$f" || { echo "FAIL  audit-volume: a data dir appeared"; fail=1; }

# The audit webhook: URL, token and CA as files, egress.
f="$out/audit-webhook.yaml"
grep -A1 'name: K9W_AUDIT_WEBHOOK_URL' "$f" | grep -q 'value: "https://logs.example.com:8443/k9w"' || { echo "FAIL  audit-webhook: URL"; fail=1; }
grep -A1 'name: K9W_AUDIT_WEBHOOK_TOKEN_FILE' "$f" | grep -q 'value: /etc/k9w/audit/token/token' || { echo "FAIL  audit-webhook: token file"; fail=1; }
grep -A1 'name: K9W_AUDIT_WEBHOOK_CA_FILE' "$f" | grep -q 'value: /etc/k9w/audit/ca/ca.crt' || { echo "FAIL  audit-webhook: CA file"; fail=1; }
grep -q 'secretName: hook$' "$f" && grep -q 'key: bearer' "$f" || { echo "FAIL  audit-webhook: the token Secret is not mounted"; fail=1; }
grep -q 'name: hook-ca' "$f" || { echo "FAIL  audit-webhook: the CA ConfigMap is not mounted"; fail=1; }
grep -B6 -A4 'cidr: 203.0.113.0/24' "$f" | grep -q 'port: 8443' || { echo "FAIL  audit-webhook: no egress rule"; fail=1; }
! grep -q 'K9W_AUDIT_WEBHOOK_TOKEN_FILE' "$out/audit-webhook-loopback.yaml" || { echo "FAIL  audit-webhook-loopback: a token without a Secret"; fail=1; }

# Rendered facts the e2e relies on.
grep -q 'path: /a/k9w$' "$out/ingress-subpath.yaml" || { echo "FAIL  ingress-subpath: path /a/k9w missing"; fail=1; }
grep -q 'value: /m/k9w$' "$out/httproute.yaml" || { echo "FAIL  httproute: PathPrefix /m/k9w missing"; fail=1; }
if grep -v '^ *#' "$out"/ingress-*.yaml "$out/httproute.yaml" | grep -qiE 'rewrite|strip'; then
  echo "FAIL  a rewrite or strip setting was rendered"
  fail=1
fi
grep -q 'resourceNames:' "$out/defaults.yaml" || { echo "FAIL  impersonate ClusterRole has no resourceNames"; fail=1; }
# A provider's apiKey goes to the Secret only, the ConfigMap gets the file path.
awk '/^kind: ConfigMap/,/^---/' "$out/ai-provider-apikey.yaml" | grep -q 'sk-inline' && { echo "FAIL  providers[].apiKey left in the ConfigMap"; fail=1; }
awk '/^kind: ConfigMap/,/^---/' "$out/ai-provider-apikey.yaml" | grep -q 'apiKeyFile: /etc/k9w/ai/keys/claude' || { echo "FAIL  providers[].apiKey: no apiKeyFile"; fail=1; }
grep -q "claude: \"$(printf sk-inline | base64)\"" "$out/ai-provider-apikey.yaml" || { echo "FAIL  providers[].apiKey not in the Secret"; fail=1; }
grep -q 'checksum/ai-apikeys' "$out/ai-provider-apikey.yaml" || { echo "FAIL  providers[].apiKey: no checksum annotation"; fail=1; }
grep -q 'name: k9w-k9w-node-health' "$out/defaults.yaml" || { echo "FAIL  node-health ClusterRole missing by default"; fail=1; }
helm template k9w "$chart" -n k9w "${url[@]}" --set rbac.nodeHealth=false | grep -q 'node-health' && { echo "FAIL  rbac.nodeHealth=false still renders node-health"; fail=1; }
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
# protect.releaseNamespace: whole namespace in a namespace made for k9w, objects in a shared one.
# env NAME VALUE FILE: the value of the env var NAME in the rendered Deployment ("" when absent).
envval() { { grep -A1 -- "name: $1\$" "$3" || true; } | sed -n 's/^ *value: "\(.*\)"$/\1/p' | head -1; }
tpl() { # name, release, namespace, helm args...
  local name="$1" rel="$2" ns="$3"
  shift 3
  if helm template "$rel" "$chart" -n "$ns" "${url[@]}" "$@" >"$out/$name.yaml" 2>"$out/$name.err"; then
    echo "ok    render  $name"
  else
    echo "FAIL  render  $name"; sed 's/^/      /' "$out/$name.err"; fail=1
  fi
}
expect() { # name, variable, want
  local got
  got="$(envval "$2" x "$out/$1.yaml")"
  [ "$got" = "$3" ] || { echo "FAIL  $1: $2 is '$got', want '$3'"; fail=1; }
}
expect defaults K9W_PROTECT_RELEASE_NAMESPACE namespace
expect defaults K9W_RELEASE_NAME ""
expect defaults K9W_FULLNAME ""
tpl protect-own-ns k9w k9w
tpl protect-release-ns prom prom
tpl protect-shared prom monitoring
tpl protect-shared-k9w-release k9w monitoring
tpl protect-shared-forced-namespace prom monitoring --set protect.releaseNamespace=namespace
tpl protect-own-ns-forced-objects prom prom --set protect.releaseNamespace=objects
tpl protect-shared-lists prom monitoring --set 'protectedNamespaces={vault}' --set serviceAccount.name=prom-sa --set persistence.enabled=true --set persistence.existingClaim=my-data
tpl protect-shared-lists-self prom monitoring --set 'protectedNamespaces={monitoring,vault}'
tpl protect-own-ns-lists prom prom --set 'protectedNamespaces={vault}'
for n in protect-own-ns protect-release-ns protect-shared-forced-namespace; do
  expect $n K9W_PROTECT_RELEASE_NAMESPACE namespace
  expect $n K9W_RELEASE_NAME ""
done
for n in protect-shared protect-shared-k9w-release protect-own-ns-forced-objects protect-shared-lists protect-shared-lists-self; do
  expect $n K9W_PROTECT_RELEASE_NAMESPACE objects
done
expect protect-shared K9W_RELEASE_NAME prom
expect protect-shared K9W_FULLNAME prom-k9w
expect protect-shared K9W_PROTECTED_NAMESPACES ""
expect protect-shared K9W_RELEASE_OBJECT_NAMES prom-k9w
expect protect-shared-k9w-release K9W_RELEASE_NAME k9w
expect protect-shared-k9w-release K9W_FULLNAME k9w
# Shared: the release namespace is not in the protected list, only the namespaces named; one named
# explicitly stays hidden whole. Not shared: it is added to the list (when one is set).
expect protect-shared-lists K9W_PROTECTED_NAMESPACES vault
expect protect-shared-lists K9W_RELEASE_OBJECT_NAMES prom-sa,my-data
expect protect-shared-lists-self K9W_PROTECTED_NAMESPACES monitoring,vault
expect protect-own-ns-lists K9W_PROTECTED_NAMESPACES prom,vault
bad protect-bad-mode "releaseNamespace" "${url[@]}" --set protect.releaseNamespace=everything
bad protect-typo "protect" "${url[@]}" --set protect.release=objects
# The refusal of rbac.namespaces naming the release namespace holds in both modes.
bad protect-shared-rbac-namespace "is the release namespace" "${url[@]}" -n monitoring --set 'rbac.namespaces={monitoring}'
bad protect-own-rbac-namespace "is the release namespace" "${url[@]}" --set 'rbac.namespaces={k9w}'

# rbac.editorSecrets: none renders nothing; namespaces a RoleBinding of <cluster>-secrets-read in each
# rbac.namespaces entry (never the release namespace); all one ClusterRoleBinding. The role only reads.
for n in defaults rbac-namespaces rbac-cluster-wide editor-secrets-none; do
  if grep -q 'secrets-read' "$out/$n.yaml"; then echo "FAIL  $n: a Secrets read was rendered without rbac.editorSecrets"; fail=1; fi
done
# secbind FILE: the bindings of the Secrets role, one "Kind/namespace" per line ("-" for none).
secbind() {
  awk -v RS='---\n' '/roleRef:/ && /name: [a-z0-9-]*secrets-read\n/ {
    kind = ($0 ~ /kind: ClusterRoleBinding/) ? "ClusterRoleBinding" : "RoleBinding"
    ns = "-"
    if (match($0, /namespace: [^\n]+/)) ns = substr($0, RSTART + 11, RLENGTH - 11)
    print kind "/" ns
  }' "$1" | sort | tr '\n' ' '
}
# secrole FILE: the rules of the ClusterRole of the Secrets read.
secrole() {
  awk -v RS='---\n' '/kind: ClusterRole\n/ && /name: k9w-k9w-secrets-read\n/ { print }' "$1" | sed -n '/^rules:/,$p'
}
for n in editor-secrets-namespaces editor-secrets-namespaces-empty editor-secrets-all editor-secrets-all-cluster-wide; do
  [ "$(secrole "$out/$n.yaml" | grep -c 'resources:')" = 1 ] && secrole "$out/$n.yaml" | grep -q 'resources: \[secrets\]' || { echo "FAIL  $n: the ClusterRole k9w-k9w-secrets-read is not on secrets alone"; fail=1; }
  [ "$(secrole "$out/$n.yaml" | grep -c 'verbs:')" = 1 ] && secrole "$out/$n.yaml" | grep -q 'verbs: \[get, list, watch\]$' || { echo "FAIL  $n: the Secrets role is not get, list, watch only"; fail=1; }
done
[ "$(secbind "$out/editor-secrets-namespaces.yaml")" = "RoleBinding/a RoleBinding/b " ] || { echo "FAIL  editor-secrets-namespaces: bindings: $(secbind "$out/editor-secrets-namespaces.yaml")"; fail=1; }
[ -z "$(secbind "$out/editor-secrets-namespaces-empty.yaml")" ] || { echo "FAIL  editor-secrets-namespaces-empty: bindings: $(secbind "$out/editor-secrets-namespaces-empty.yaml")"; fail=1; }
for n in editor-secrets-all editor-secrets-all-cluster-wide; do
  [ "$(secbind "$out/$n.yaml")" = "ClusterRoleBinding/- " ] || { echo "FAIL  $n: bindings: $(secbind "$out/$n.yaml")"; fail=1; }
done
# Only the editor group is bound; the release namespace never gets a Secrets RoleBinding.
for n in editor-secrets-namespaces editor-secrets-all; do
  awk -v RS='---\n' '/roleRef:/ && /name: [a-z0-9-]*secrets-read\n/' "$out/$n.yaml" | grep -q 'name: "k9w:viewer"\|name: "k9w:admin"' && { echo "FAIL  $n: the Secrets role is bound to more than the editors"; fail=1; }
  awk -v RS='---\n' '/kind: RoleBinding/ && /name: [a-z0-9-]*secrets-read\n/' "$out/$n.yaml" | grep -q 'namespace: k9w$' && { echo "FAIL  $n: a Secrets RoleBinding in the release namespace"; fail=1; }
done
# With "all", k9w hides its own Secrets itself in both protect modes (the editor sees the others).
tpl editor-secrets-all-own-ns prom prom --set rbac.editorSecrets=all
tpl editor-secrets-all-shared prom monitoring --set rbac.editorSecrets=all --set ai.existingSecret=my-ai --set ingress.enabled=true --set ingress.host=k9w.example.com --set ingress.tls.secretName=my-tls
tpl editor-secrets-all-shared-forced-namespace prom monitoring --set rbac.editorSecrets=all --set protect.releaseNamespace=namespace
expect editor-secrets-all-own-ns K9W_PROTECT_RELEASE_NAMESPACE namespace
expect editor-secrets-all-shared K9W_PROTECT_RELEASE_NAMESPACE objects
expect editor-secrets-all-shared-forced-namespace K9W_PROTECT_RELEASE_NAMESPACE namespace
# In objects mode the Secrets the pod mounts are k9w's own objects too.
expect editor-secrets-all-shared K9W_RELEASE_OBJECT_NAMES prom-k9w,my-ai,my-tls
tpl editor-secrets-all-shared-alerts prom monitoring --set rbac.editorSecrets=all --set alerts.telegram.existingSecret=my-tg --set alerts.telegram.existingTokensSecret=my-tg-all --set alerts.telegram.clusters.prod.existingSecret=my-tg-prod --set alerts.mattermostCompatible.existingSecrets=my-mm-all --set alerts.mattermostCompatible.clusters.prod.existingSecret=my-mm-prod
expect editor-secrets-all-shared-alerts K9W_RELEASE_OBJECT_NAMES prom-k9w,my-tg,my-tg-all,my-tg-prod,my-mm-all,my-mm-prod
tpl editor-secrets-all-shared-metrics prom monitoring --set rbac.editorSecrets=all --set metrics.existingSecrets=my-metrics-dir --set 'metrics.clusters.prod.url=http://prom:9090' --set 'metrics.clusters.prod.auth.type=bearer' --set 'metrics.clusters.prod.auth.existingSecret=my-prod-metric'
expect editor-secrets-all-shared-metrics K9W_RELEASE_OBJECT_NAMES prom-k9w,my-metrics-dir,my-prod-metric
grep -q 'name: monitoring-prom-k9w-secrets-read$' "$out/editor-secrets-all-shared.yaml" || { echo "FAIL  editor-secrets-all-shared: no Secrets role"; fail=1; }
bad editor-secrets-namespaces-cluster-wide "use rbac.editorSecrets=all" "${url[@]}" --set rbac.editorSecrets=namespaces --set rbac.editorClusterWide=true
bad editor-secrets-bad-value "editorSecrets" "${url[@]}" --set rbac.editorSecrets=everything
bad editor-secrets-namespaces-release-namespace "is the release namespace" "${url[@]}" --set rbac.editorSecrets=namespaces --set 'rbac.namespaces={k9w}'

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

# Declarative multi-cluster (clusters.remote): ConfigMap holds config with *File paths only,
# never plaintext secrets; existingSecret mounts under /etc/k9w/clusters/secrets/<id>/,
# inline credentials go to <fullname>-clusters-creds Secret, and protect.releaseNamespace=objects
# hides every existingSecret in K9W_RELEASE_OBJECT_NAMES.
good clusters-remote-existing-kc "${url[@]}" \
  --set 'clusters.remote[0].id=prod' \
  --set 'clusters.remote[0].displayName=Production' \
  --set 'clusters.remote[0].label=PROD' \
  --set 'clusters.remote[0].color=red' \
  --set 'clusters.remote[0].existingSecret=k9w-prod-kc' \
  --set 'clusters.remote[0].kubeconfigKey=kc' \
  --set 'clusters.remote[0].context=prod-ctx'
f="$out/clusters-remote-existing-kc.yaml"
grep -A1 'name: K9W_CLUSTERS_CONFIG$' "$f" | grep -q 'value: /etc/k9w/clusters/config.yaml' || { echo "FAIL  clusters-remote-existing-kc: K9W_CLUSTERS_CONFIG missing"; fail=1; }
grep -q '^  name: k9w-clusters$' "$f" && grep -q 'kind: ConfigMap' "$f" || { echo "FAIL  clusters-remote-existing-kc: ConfigMap k9w-clusters missing"; fail=1; }
grep -q 'kubeconfigFile: /etc/k9w/clusters/secrets/prod/kubeconfig' "$f" || { echo "FAIL  clusters-remote-existing-kc: kubeconfigFile missing"; fail=1; }
grep -q 'secretName: k9w-prod-kc$' "$f" && grep -q 'mountPath: /etc/k9w/clusters/secrets/prod$' "$f" || { echo "FAIL  clusters-remote-existing-kc: existingSecret not mounted"; fail=1; }
grep -q 'checksum/clusters-config:' "$f" || { echo "FAIL  clusters-remote-existing-kc: checksum/clusters-config missing"; fail=1; }
! grep -qE 'name: k9w-clusters-creds$|checksum/clusters-creds' "$f" || { echo "FAIL  clusters-remote-existing-kc: creds Secret rendered for existingSecret only"; fail=1; }

good clusters-remote-existing-token "${url[@]}" \
  --set 'clusters.remote[0].id=staging' \
  --set 'clusters.remote[0].server=https://staging.example.com:6443' \
  --set 'clusters.remote[0].existingSecret=k9w-stg-secret' \
  --set 'clusters.remote[0].tokenKey=token' \
  --set 'clusters.remote[0].caKey=ca.crt' \
  --set 'clusters.remote[0].access[0].subject=group' \
  --set 'clusters.remote[0].access[0].name=k9w:viewer' \
  --set 'clusters.remote[0].access[0].role=viewer' \
  --set 'clusters.remote[0].access[0].namespaces[0]=app' \
  --set 'clusters.remote[0].access[1].subject=user' \
  --set 'clusters.remote[0].access[1].name=alice' \
  --set 'clusters.remote[0].access[1].role=editor' \
  --set 'clusters.remote[0].access[1].namespaces[0]=app'
f="$out/clusters-remote-existing-token.yaml"
grep -q 'tokenFile: /etc/k9w/clusters/secrets/staging/token' "$f" && grep -q 'caFile: /etc/k9w/clusters/secrets/staging/ca.crt' "$f" || { echo "FAIL  clusters-remote-existing-token: tokenFile/caFile missing"; fail=1; }

good clusters-remote-existing-cert "${url[@]}" \
  --set 'clusters.remote[0].id=dev' \
  --set 'clusters.remote[0].server=https://dev.example.com:6443' \
  --set 'clusters.remote[0].existingSecret=k9w-dev-cert' \
  --set 'clusters.remote[0].clientCertKey=tls.crt' \
  --set 'clusters.remote[0].clientKeyKey=tls.key'
grep -q 'clientCertFile: /etc/k9w/clusters/secrets/dev/tls.crt' "$out/clusters-remote-existing-cert.yaml" || { echo "FAIL  clusters-remote-existing-cert: clientCertFile missing"; fail=1; }

good clusters-remote-inline "${url[@]}" \
  --set 'clusters.remote[0].id=inline-a' \
  --set 'clusters.remote[0].kubeconfig=KUBECONFIG-SECRET-MARKER' \
  --set 'clusters.remote[1].id=inline-b' \
  --set 'clusters.remote[1].server=https://b.example.com:6443' \
  --set 'clusters.remote[1].token=TOKEN-SECRET-MARKER' \
  --set 'clusters.remote[1].caData=CA-CERT-MARKER'
f="$out/clusters-remote-inline.yaml"
grep -q '^  name: k9w-clusters-creds$' "$f" || { echo "FAIL  clusters-remote-inline: Secret k9w-clusters-creds missing"; fail=1; }
grep -q 'checksum/clusters-creds:' "$f" || { echo "FAIL  clusters-remote-inline: checksum/clusters-creds missing"; fail=1; }
grep -q 'kubeconfigFile: /etc/k9w/clusters/creds/inline-a.kubeconfig' "$f" && grep -q 'tokenFile: /etc/k9w/clusters/creds/inline-b.token' "$f" || { echo "FAIL  clusters-remote-inline: *File paths missing in ConfigMap"; fail=1; }
! awk -v RS='---\n' '/^kind: ConfigMap$/ && /name: k9w-clusters$/' "$f" | grep -qE 'KUBECONFIG-SECRET-MARKER|TOKEN-SECRET-MARKER|CA-CERT-MARKER' || { echo "FAIL  clusters-remote-inline: plaintext credential leaked into ConfigMap"; fail=1; }

tpl clusters-remote-shared-ns prom monitoring \
  --set rbac.editorSecrets=all \
  --set 'clusters.remote[0].id=prod' \
  --set 'clusters.remote[0].existingSecret=prod-cluster-secret'
expect clusters-remote-shared-ns K9W_RELEASE_OBJECT_NAMES prom-k9w,prod-cluster-secret

good clusters-older-values "${url[@]}" --set clusters=null
! grep -q 'K9W_CLUSTERS_CONFIG' "$out/defaults.yaml" && ! grep -q 'name: k9w-clusters-creds$' "$out/defaults.yaml" && ! awk -v RS='---\n' '/^kind: ConfigMap$/ && /name: k9w-clusters$/' "$out/defaults.yaml" | grep -q 'kind: ConfigMap' || { echo "FAIL  defaults: declarative clusters rendered when empty"; fail=1; }

# Debug containers (ADR 0027): off by default (no pods/ephemeralcontainers, no sweeper ClusterRole).
! grep -q 'pods/ephemeralcontainers' "$out/defaults.yaml" || { echo "FAIL  defaults: pods/ephemeralcontainers granted when features.debug is off"; fail=1; }
! grep -q 'debug-sweeper' "$out/defaults.yaml" || { echo "FAIL  defaults: debug-sweeper ClusterRole rendered when off"; fail=1; }
! grep -q 'K9W_FEATURE_DEBUG' "$out/defaults.yaml" || { echo "FAIL  defaults: K9W_FEATURE_DEBUG set when off"; fail=1; }
! grep -q 'K9W_DEBUG_CLUSTERS' "$out/defaults.yaml" || { echo "FAIL  defaults: K9W_DEBUG_CLUSTERS set when empty"; fail=1; }
! grep -q 'K9W_DEBUG_SWEEPER' "$out/defaults.yaml" || { echo "FAIL  defaults: K9W_DEBUG_SWEEPER set when off"; fail=1; }
grep -A1 'name: K9W_DEBUG_IMAGES$' "$out/defaults.yaml" | grep -q 'basic shell tools' || { echo "FAIL  defaults: K9W_DEBUG_IMAGES missing default description"; fail=1; }
grep -A1 'name: K9W_DEBUG_IMAGES$' "$out/defaults.yaml" | grep -q 'network troubleshooting' || { echo "FAIL  defaults: K9W_DEBUG_IMAGES missing netshoot description"; fail=1; }
grep -A1 'name: K9W_DEBUG_IMAGES$' "$out/defaults.yaml" | grep -q 'apk package manager' || { echo "FAIL  defaults: K9W_DEBUG_IMAGES missing alpine description"; fail=1; }
good debug-on "${url[@]}" --set features.exec=true --set features.debug=true
f="$out/debug-on.yaml"
grep -A1 'name: K9W_FEATURE_DEBUG$' "$f" | grep -q 'value: "true"' || { echo "FAIL  debug-on: K9W_FEATURE_DEBUG missing"; fail=1; }
grep -A1 'resources: \[pods/ephemeralcontainers\]$' "$f" | grep -q 'verbs: \[get, patch, update\]$' || { echo "FAIL  debug-on: pods/ephemeralcontainers rule missing from editor ClusterRole"; fail=1; }
! grep -q 'debug-sweeper' "$f" || { echo "FAIL  debug-on: debug-sweeper rendered when off"; fail=1; }
good debug-sweeper "${url[@]}" --set features.exec=true --set features.debug=true \
  --set debug.sweeper.enabled=true --set debug.node.enabled=true --set debug.node.namespace=ops \
  --set debug.podTTL=30m --set debug.sysadminProfile=true \
  --set 'debug.images={busybox:1.36,alpine:3.21}'
f="$out/debug-sweeper.yaml"
grep -q 'name: k9w-k9w-debug-sweeper$' "$f" || { echo "FAIL  debug-sweeper: ClusterRole missing"; fail=1; }
grep -A12 'name: k9w-k9w-debug-sweeper$' "$f" | grep -q 'verbs: \[list, delete\]$' || { echo "FAIL  debug-sweeper: pods list,delete rule missing"; fail=1; }
grep -A1 'name: K9W_DEBUG_SWEEPER$' "$f" | grep -q 'value: "true"' || { echo "FAIL  debug-sweeper: K9W_DEBUG_SWEEPER missing"; fail=1; }
grep -A1 'name: K9W_DEBUG_NODE_ENABLED$' "$f" | grep -q 'value: "true"' || { echo "FAIL  debug-sweeper: K9W_DEBUG_NODE_ENABLED missing"; fail=1; }
grep -A1 'name: K9W_DEBUG_NODE_NAMESPACE$' "$f" | grep -q 'value: "ops"' || { echo "FAIL  debug-sweeper: K9W_DEBUG_NODE_NAMESPACE missing"; fail=1; }
grep -A1 'name: K9W_DEBUG_POD_TTL$' "$f" | grep -q 'value: "30m"' || { echo "FAIL  debug-sweeper: K9W_DEBUG_POD_TTL missing"; fail=1; }
grep -A1 'name: K9W_DEBUG_SYSADMIN_PROFILE$' "$f" | grep -q 'value: "true"' || { echo "FAIL  debug-sweeper: K9W_DEBUG_SYSADMIN_PROFILE missing"; fail=1; }
grep -A1 'name: K9W_DEBUG_IMAGES$' "$f" | grep -q 'value: "\[{\\"description\\":\\"\\",\\"image\\":\\"busybox:1.36\\"},{\\"description\\":\\"\\",\\"image\\":\\"alpine:3.21\\"}\]"' || { echo "FAIL  debug-sweeper: K9W_DEBUG_IMAGES legacy strings not normalised"; fail=1; }
good debug-structured-images "${url[@]}" --set features.exec=true --set features.debug=true \
  --set 'debug.images[0].image=registry.internal/net:v1' --set 'debug.images[0].description=network tools' \
  --set 'debug.images[1]=busybox:1.36'
f="$out/debug-structured-images.yaml"
grep -A1 'name: K9W_DEBUG_IMAGES$' "$f" | grep -q 'value: "\[{\\"description\\":\\"network tools\\",\\"image\\":\\"registry.internal/net:v1\\"},{\\"description\\":\\"\\",\\"image\\":\\"busybox:1.36\\"}\]"' || { echo "FAIL  debug-structured-images: K9W_DEBUG_IMAGES mismatch"; fail=1; }
good debug-empty-images "${url[@]}" --set features.exec=true --set features.debug=true --set-json 'debug.images=[]'
grep -A1 'name: K9W_DEBUG_IMAGES$' "$out/debug-empty-images.yaml" | grep -q 'value: "\[\]"' || { echo "FAIL  debug-empty-images: K9W_DEBUG_IMAGES not []"; fail=1; }
good debug-clusters "${url[@]}" --set features.exec=true --set features.debug=true \
  --set debug.clusters.default.enabled=true \
  --set debug.clusters.default.node.enabled=true \
  --set debug.clusters.default.node.namespace=ops-debug \
  --set debug.clusters.prod.enabled=true \
  --set debug.clusters.prod.node.enabled=false
f="$out/debug-clusters.yaml"
grep -A1 'name: K9W_DEBUG_CLUSTERS$' "$f" | grep -q 'value: "{\\"default\\":{\\"enabled\\":true,\\"node\\":{\\"enabled\\":true,\\"namespace\\":\\"ops-debug\\"}},\\"prod\\":{\\"enabled\\":true,\\"node\\":{\\"enabled\\":false}}}"' || { echo "FAIL  debug-clusters: K9W_DEBUG_CLUSTERS mismatch"; fail=1; }
good debug-older-values "${url[@]}" --set debug=null

# Render matrix additions: combined debug profile, primary-off/remote-on debug, airgap registry +
# imagePullSecrets + shared-ns protection, combined Telegram + Mattermost alerts, low-privilege
# external-RBAC / shared-identity remote cluster, viewNodes + viewer-only, timezone, null replicas + strategy.
good debug-full-matrix "${url[@]}" --set features.exec=true --set features.debug=true \
  --set debug.clusters.default.enabled=true --set debug.clusters.default.node.enabled=true --set debug.clusters.default.node.namespace=ops-debug \
  --set debug.clusters.prod.enabled=true --set debug.clusters.prod.node.enabled=false \
  --set 'debug.images[0].image=registry.internal/debug/netshoot:v0.13' --set 'debug.images[0].description=internal netshoot' \
  --set 'debug.images[1].image=registry.internal/debug/busybox:1.36' --set 'debug.images[1].description=internal shell' \
  --set debug.podTTL=2h --set debug.sysadminProfile=true --set debug.sweeper.enabled=true
f="$out/debug-full-matrix.yaml"
grep -A1 'name: K9W_FEATURE_EXEC$' "$f" | grep -q 'value: "true"' || { echo "FAIL  debug-full-matrix: K9W_FEATURE_EXEC"; fail=1; }
grep -A1 'name: K9W_FEATURE_DEBUG$' "$f" | grep -q 'value: "true"' || { echo "FAIL  debug-full-matrix: K9W_FEATURE_DEBUG"; fail=1; }
grep -A1 'name: K9W_DEBUG_POD_TTL$' "$f" | grep -q 'value: "2h"' || { echo "FAIL  debug-full-matrix: K9W_DEBUG_POD_TTL"; fail=1; }
grep -A1 'name: K9W_DEBUG_SYSADMIN_PROFILE$' "$f" | grep -q 'value: "true"' || { echo "FAIL  debug-full-matrix: K9W_DEBUG_SYSADMIN_PROFILE"; fail=1; }
grep -A1 'name: K9W_DEBUG_SWEEPER$' "$f" | grep -q 'value: "true"' || { echo "FAIL  debug-full-matrix: K9W_DEBUG_SWEEPER"; fail=1; }
grep -A1 'name: K9W_DEBUG_IMAGES$' "$f" | grep -q 'registry.internal/debug/netshoot:v0.13' || { echo "FAIL  debug-full-matrix: custom debug.images"; fail=1; }
grep -A1 'name: K9W_DEBUG_CLUSTERS$' "$f" | grep -q 'ops-debug' || { echo "FAIL  debug-full-matrix: debug.clusters"; fail=1; }
grep -A1 'resources: \[pods/ephemeralcontainers\]$' "$f" | grep -q 'verbs: \[get, patch, update\]$' || { echo "FAIL  debug-full-matrix: ephemeralcontainers RBAC"; fail=1; }
grep -A12 'name: k9w-k9w-debug-sweeper$' "$f" | grep -q 'verbs: \[list, delete\]$' || { echo "FAIL  debug-full-matrix: sweeper RBAC"; fail=1; }

good debug-primary-off-remote-on "${url[@]}" --set features.exec=true --set features.debug=true \
  --set debug.clusters.default.enabled=false --set debug.clusters.prod.enabled=true
grep -A1 'name: K9W_DEBUG_CLUSTERS$' "$out/debug-primary-off-remote-on.yaml" | grep -q 'value: "{\\"default\\":{\\"enabled\\":false},\\"prod\\":{\\"enabled\\":true}}"' || { echo "FAIL  debug-primary-off-remote-on: K9W_DEBUG_CLUSTERS mismatch"; fail=1; }

good airgap-registry "${url[@]}" \
  --set image.repository=registry.internal.corp/platform/k9w --set image.tag=0.6.0 --set image.pullPolicy=Always \
  --set 'imagePullSecrets[0].name=corp-regcred' \
  --set 'debug.images[0].image=registry.internal.corp/tools/busybox:1.36' --set 'debug.images[0].description=internal busybox' \
  --set 'extraVolumes[0].name=corp-ca' --set 'extraVolumes[0].configMap.name=corp-ca' \
  --set 'extraVolumeMounts[0].name=corp-ca' --set 'extraVolumeMounts[0].mountPath=/etc/corp-ca' --set 'extraVolumeMounts[0].readOnly=true' \
  --set 'extraEnv[0].name=SSL_CERT_DIR' --set 'extraEnv[0].value=/etc/ssl/certs:/etc/corp-ca'
f="$out/airgap-registry.yaml"
grep -q 'image: "registry.internal.corp/platform/k9w:0.6.0"' "$f" || { echo "FAIL  airgap-registry: custom image missing"; fail=1; }
grep -A2 'imagePullSecrets:' "$f" | grep -q 'name: corp-regcred' || { echo "FAIL  airgap-registry: imagePullSecrets missing"; fail=1; }
grep -A1 'name: K9W_DEBUG_IMAGES$' "$f" | grep -q 'registry.internal.corp/tools/busybox:1.36' || { echo "FAIL  airgap-registry: internal debug image missing"; fail=1; }
tpl airgap-shared-ns prom monitoring --set 'imagePullSecrets[0].name=corp-regcred'
expect airgap-shared-ns K9W_RELEASE_OBJECT_NAMES prom-k9w,corp-regcred

good alerts-both-channels "${url[@]}" \
  --set alerts.enabled=true \
  --set alerts.telegram.clusters.default.chatId=-1001234567890 --set alerts.telegram.clusters.default.token=123456:TG-BOTH \
  --set alerts.mattermostCompatible.clusters.default.apiUrl=https://bot-gw.example.com --set alerts.mattermostCompatible.clusters.default.wsUrl=wss://chat.example.com/api/v4/websocket \
  --set alerts.mattermostCompatible.clusters.default.channelId=chan000000000000000alerts0 --set alerts.mattermostCompatible.clusters.default.delivery=both \
  --set alerts.mattermostCompatible.clusters.default.token=MM-BOTH-TOK \
  --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com --set alerts.mattermostCompatible.clusters.prod.token=MM-PROD-TOK \
  --set networkPolicy.strict=true --set 'networkPolicy.apiServer.cidrs={10.0.0.1/32}' \
  --set 'networkPolicy.ingressFrom[0].podSelector.matchLabels.app=ingress' \
  --set 'networkPolicy.telegram.to[0].ipBlock.cidr=149.154.160.0/20' \
  --set 'networkPolicy.mattermostCompatible.to[0].ipBlock.cidr=198.51.100.0/24'
f="$out/alerts-both-channels.yaml"
grep -q '^  name: k9w-alerts-config$' "$f" && grep -q '^  name: k9w-alerts-tokens$' "$f" && grep -q '^  name: k9w-alerts-mm-tokens$' "$f" || { echo "FAIL  alerts-both-channels: missing ConfigMap or Secrets"; fail=1; }
grep -A1 'name: K9W_ALERTS_TELEGRAM_TOKENS_DIR$' "$f" | grep -q '/etc/k9w/alerts/tokens' && grep -A1 'name: K9W_ALERTS_MATTERMOST_TOKENS_DIR$' "$f" | grep -q '/etc/k9w/alerts/mm-tokens' || { echo "FAIL  alerts-both-channels: token dirs missing"; fail=1; }
grep -q 'cidr: 149.154.160.0/20' "$f" && grep -q 'cidr: 198.51.100.0/24' "$f" || { echo "FAIL  alerts-both-channels: egress rules missing"; fail=1; }
awk '/^  name: k9w-alerts-config$/,/^---$/' "$f" | grep -qE 'TG-BOTH|MM-BOTH-TOK|MM-PROD-TOK' && { echo "FAIL  alerts-both-channels: token leaked in ConfigMap"; fail=1; }

good low-priv-rbac-and-remote "${url[@]}" \
  --set rbac.createDefaultBindings=false --set serviceAccount.name=k9w-minimal \
  --set rbac.nodeHealth=false --set pulses.history=false --set history.enabled=false \
  --set 'clusters.remote[0].id=ro-edge' --set 'clusters.remote[0].existingSecret=ro-edge-kubeconfig' \
  --set 'clusters.remote[0].access[0].subject=group' --set 'clusters.remote[0].access[0].name=k9w:viewer' --set 'clusters.remote[0].access[0].role=viewer'
f="$out/low-priv-rbac-and-remote.yaml"
grep -q 'serviceAccountName: k9w-minimal$' "$f" || { echo "FAIL  low-priv-rbac-and-remote: existing SA not used"; fail=1; }
! grep -qE '^kind: ServiceAccount$|k9w-k9w-edit$|k9w-k9w-view$|k9w-k9w-node-health$|k9w-k9w-pulses$|k9w-k9w-history$' "$f" || { echo "FAIL  low-priv-rbac-and-remote: unexpected SA or ClusterRole rendered"; fail=1; }
grep -A1 'name: K9W_CLUSTERS_CONFIG$' "$f" | grep -q '/etc/k9w/clusters/config.yaml' || { echo "FAIL  low-priv-rbac-and-remote: K9W_CLUSTERS_CONFIG missing"; fail=1; }

good view-nodes-viewer-only "${url[@]}" --set 'auth.groups={k9w:viewer}' --set rbac.viewNodes=true
f="$out/view-nodes-viewer-only.yaml"
grep -A16 'name: k9w-k9w-view-nodes$' "$f" | grep -q 'name: "k9w:viewer"' || { echo "FAIL  view-nodes-viewer-only: viewer missing"; fail=1; }
! awk -v RS='---\n' '/kind: ClusterRoleBinding/ && /name: k9w-k9w-view-nodes\n/' "$f" | grep -q 'name: "k9w:editor"' || { echo "FAIL  view-nodes-viewer-only: editor bound even though not in auth.groups"; fail=1; }

good timezone-set "${url[@]}" --set timezone=Asia/Ho_Chi_Minh
grep -A1 'name: K9W_TIMEZONE$' "$out/timezone-set.yaml" | grep -q 'value: "Asia/Ho_Chi_Minh"' || { echo "FAIL  timezone-set: K9W_TIMEZONE missing"; fail=1; }

good older-values-strategy "${url[@]}" --set replicaCount=null --set strategy.type=Recreate
grep -q '  replicas: 1$' "$out/older-values-strategy.yaml" || { echo "FAIL  older-values-strategy: replicas defaulted to 0 instead of 1"; fail=1; }

# Every optional block switched on:
# 1) Single-replica full matrix (enables audit.persistence + audit.webhook + S3 credentials + telegram existingSecrets + mattermostCompatible inline token & per-cluster existingSecret).
all_common=(
  --set ingress.enabled=true --set ingress.host=k9w.example.com --set ingress.className=nginx --set ingress.tls.secretName=k9w-tls
  --set httpRoute.enabled=true --set httpRoute.hostname=k9w.example.com --set 'httpRoute.parentRefs[0].name=public' --set 'httpRoute.parentRefs[0].namespace=gateway-system'
  --set features.readOnly=false --set features.exec=true --set features.secretReveal=true --set features.portForward=true --set features.debug=true
  --set portForwardOrigin=https://pf.example.com
  --set 'trustedProxies={10.244.0.0/16}' --set timezone=UTC
  --set debug.sysadminProfile=true --set debug.node.enabled=true --set debug.node.namespace=ops-debug
  --set debug.clusters.default.enabled=true --set debug.clusters.default.node.enabled=true --set debug.clusters.default.node.namespace=ops-debug
  --set debug.clusters.prod.enabled=true --set debug.clusters.prod.node.enabled=false
  --set debug.sweeper.enabled=true
  --set ai.enabled=true
  --set 'ai.config.providers[0].id=claude' --set 'ai.config.providers[0].type=anthropic' --set 'ai.config.providers[0].apiKey=sk-fake-all' --set 'ai.config.providers[0].models[0].id=claude-opus-5-5'
  --set 'ai.config.providers[1].id=local' --set 'ai.config.providers[1].type=openai-compatible' --set 'ai.config.providers[1].baseURL=http://ollama.ai:11434/v1' --set 'ai.config.providers[1].allowInsecure=true' --set 'ai.config.providers[1].models[0].id=qwen3'
  --set 'ai.config.allowedGroups={k9w:editor,k9w:super-admin}'
  --set 'metrics.clusters.default.url=https://prom.monitoring.svc:9090' --set 'metrics.clusters.default.auth.type=bearer' --set 'metrics.clusters.default.auth.secret=fake-prom-tok' --set 'metrics.clusters.default.caConfigMap=prom-ca'
  --set 'metrics.clusters.prod.url=https://vm.example.com/select/0/prometheus' --set 'metrics.clusters.prod.direct=true' --set 'metrics.clusters.prod.filter=cluster="prod"' --set 'metrics.clusters.prod.auth.type=bearer' --set 'metrics.clusters.prod.auth.existingSecret=vm-prod-sec'
  --set 'clusters.remote[0].id=prod' --set 'clusters.remote[0].displayName=Production' --set 'clusters.remote[0].existingSecret=prod-kubeconfig'
  --set history.enabled=true --set history.secrets=true
  --set pulses.history=true
  --set rightsizing.enabled=true
  --set volumeStats.enabled=true --set volumeStats.caConfigMap=kubelet-ca
  --set alerts.enabled=true --set alerts.certificateExpiry=true --set alerts.publicURL=https://k9w.example.com
  --set audit.webhook.url=https://siem.example.com/audit --set audit.webhook.tokenSecret.name=audit-hook-tok --set audit.webhook.caConfigMap=audit-ca
  --set backup.objectStorage.enabled=true --set backup.objectStorage.endpoint=https://s3.eu-west-1.amazonaws.com --set backup.objectStorage.bucket=k9w-backups --set backup.objectStorage.caConfigMap=s3-ca --set "backup.objectStorage.recipients={$r1}"
  --set networkPolicy.enabled=true --set networkPolicy.strict=true
  --set 'networkPolicy.ingressFrom[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=ingress-system'
  --set 'networkPolicy.apiServer.cidrs={10.96.0.1/32}'
  --set networkPolicy.ai.enabled=true --set 'networkPolicy.ai.to[0].ipBlock.cidr=203.0.113.0/24' --set 'networkPolicy.ai.ports={443,11434}'
  --set networkPolicy.metrics.enabled=true --set 'networkPolicy.metrics.to[0].ipBlock.cidr=198.51.100.10/32' --set 'networkPolicy.metrics.ports={9090,443}'
  --set 'networkPolicy.egressToClusters[0].cidrs={203.0.113.10/32}' --set 'networkPolicy.egressToClusters[0].ports={6443}'
  --set networkPolicy.audit.enabled=true --set 'networkPolicy.audit.to[0].ipBlock.cidr=198.51.100.20/32'
  --set 'networkPolicy.kubelet.cidrs={10.0.0.0/24}'
  --set networkPolicy.telegram.enabled=true --set 'networkPolicy.telegram.to[0].ipBlock.cidr=149.154.160.0/20'
  --set networkPolicy.mattermostCompatible.enabled=true --set 'networkPolicy.mattermostCompatible.to[0].ipBlock.cidr=198.51.100.0/24'
  --set 'networkPolicy.objectStorage.to[0].ipBlock.cidr=198.51.100.30/32'
  --set 'networkPolicy.extraEgress[0].to[0].ipBlock.cidr=192.0.2.1/32' --set 'networkPolicy.extraEgress[0].ports[0].port=8443' --set 'networkPolicy.extraEgress[0].ports[0].protocol=TCP'
)
good all-optional-single "${all_common[@]}" \
  --set replicaCount=1 \
  --set audit.persistence.enabled=true --set audit.persistence.size=2Gi \
  --set alerts.telegram.existingSecrets=tg-all-sec --set alerts.telegram.clusters.default.chatId=-1001234567890 \
  --set alerts.mattermostCompatible.clusters.default.apiUrl=https://bot-gw.example.com --set alerts.mattermostCompatible.clusters.default.wsUrl=wss://chat.example.com/api/v4/websocket --set alerts.mattermostCompatible.clusters.default.channelId=chan000000000000000alerts0 --set alerts.mattermostCompatible.clusters.default.token=fake-mm-token \
  --set alerts.mattermostCompatible.clusters.prod.apiUrl=https://chat.example.com --set alerts.mattermostCompatible.clusters.prod.existingSecret=mm-prod-sec \
  --set backup.objectStorage.credentials.existingSecret=s3-creds
f="$out/all-optional-single.yaml"
for k in '^kind: Ingress$' '^kind: HTTPRoute$' '^kind: PersistentVolumeClaim$' '^kind: NetworkPolicy$' '^kind: ValidatingAdmissionPolicy$' 'name: k9w-alerts-config$' 'name: k9w-alerts-mm-tokens$' 'name: k9w-ai-apikeys$' 'name: k9w-metrics-secrets$' 'name: k9w-k9w-volstats$' 'name: k9w-k9w-rightsizing$' 'name: k9w-k9w-debug-sweeper$'; do
  grep -q "$k" "$f" || { echo "FAIL  all-optional-single: missing $k"; fail=1; }
done

# 2) HA replicaCount=2 full matrix (RollingUpdate + PDB + topologySpread + S3 webIdentity + telegram inline token & per-cluster existingSecret + mattermostCompatible existingSecrets).
good all-optional-ha "${all_common[@]}" \
  --set replicaCount=2 \
  --set podDisruptionBudget.enabled=true --set podDisruptionBudget.minAvailable=1 \
  --set strategy.type=RollingUpdate --set strategy.rollingUpdate.maxUnavailable=0 --set strategy.rollingUpdate.maxSurge=1 \
  --set 'topologySpreadConstraints[0].maxSkew=1' --set 'topologySpreadConstraints[0].topologyKey=topology.kubernetes.io/zone' --set 'topologySpreadConstraints[0].whenUnsatisfiable=ScheduleAnyway' \
  --set alerts.telegram.clusters.default.token=123456:fake-tg-token --set alerts.telegram.clusters.default.chatId=-1001234567890 \
  --set alerts.telegram.clusters.prod.existingSecret=tg-prod-sec \
  --set alerts.mattermostCompatible.existingSecrets=mm-all-sec \
  --set alerts.mattermostCompatible.clusters.default.apiUrl=https://bot-gw.example.com --set alerts.mattermostCompatible.clusters.default.wsUrl=wss://chat.example.com/api/v4/websocket --set alerts.mattermostCompatible.clusters.default.channelId=chan000000000000000alerts0 \
  --set backup.objectStorage.webIdentity.roleArn=arn:aws:iam::123456789012:role/k9w-backup --set backup.objectStorage.webIdentity.stsCaConfigMap=sts-ca \
  --set 'networkPolicy.objectStorage.stsTo[0].ipBlock.cidr=198.51.100.40/32'
f="$out/all-optional-ha.yaml"
for k in '^kind: Ingress$' '^kind: HTTPRoute$' '^kind: PodDisruptionBudget$' '^kind: NetworkPolicy$' '  replicas: 2$' 'name: K9W_REPLICAS$' 'name: k9w-alerts-config$' 'name: k9w-alerts-tokens$' 'secretName: mm-all-sec$' 'name: K9W_BACKUP_S3_ROLE_ARN$'; do
  grep -q "$k" "$f" || { echo "FAIL  all-optional-ha: missing $k"; fail=1; }
done

echo "== refuse"
bad volstats-insecure-and-ca "exclude each other" "${url[@]}" --set volumeStats.enabled=true --set volumeStats.insecureSkipTLSVerify=true --set volumeStats.caConfigMap=ca
bad volstats-strict-no-kubelet-cidrs "networkPolicy.kubelet.cidrs" "${url[@]}" --set volumeStats.enabled=true --set networkPolicy.strict=true --set "networkPolicy.ingressFrom[0].podSelector.matchLabels.a=b" --set "networkPolicy.apiServer.cidrs={172.18.0.2/32}"
bad volstats-bad-interval "interval" "${url[@]}" --set volumeStats.interval=soon
bad obi-bad-port "port" "${url[@]}" --set trafficMap.obi.enabled=true --set trafficMap.obi.port=0
bad obi-servicemonitor-interval "interval" "${url[@]}" --set trafficMap.obi.serviceMonitor.interval=often
bad obi-privileged "obi" "${url[@]}" --set trafficMap.obi.enabled=true --set trafficMap.obi.privileged=true
bad traffic-map-bad-source "source" "${url[@]}" --set trafficMap.source=jaeger
bad traffic-map-unknown-key "additional properties" "${url[@]}" --set trafficMap.unknownKey=true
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
bad debug-custom-images-removed "customImages" "${url[@]}" --set debug.customImages=true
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
bad ingress-host-url-differ "differ" --set externalURL=https://x.example.com --set ingress.host=k9w.example.com
bad route-ingress-differ "differ" --set ingress.host=a.example.com --set httpRoute.hostname=b.example.com
bad ingress-host-scheme "host" --set ingress.host=https://k9w.example.com
bad ingress-path-dotdot "path segments" --set ingress.host=a.example.com --set ingress.path=/a/../b
bad ai-apikeys-removed "additional properties" "${url[@]}" --set ai.enabled=true --set ai.apiKeys.claude=sk
bad ai-apikeys-typo "apiKeys" "${url[@]}" --set ai.enabled=true --set 'ai.config.providers[0].id=claude' --set 'ai.config.providers[0].apiKeys=sk-typo'
bad ai-apikey-and-file "excludes apiKeyFile" "${url[@]}" --set ai.enabled=true --set 'ai.config.providers[0].id=claude' --set 'ai.config.providers[0].apiKey=sk' --set 'ai.config.providers[0].apiKeyFile=/x'
bad ai-apikey-and-secret "exclude each other" "${url[@]}" --set ai.enabled=true --set ai.existingSecret=x --set 'ai.config.providers[0].id=claude' --set 'ai.config.providers[0].apiKey=sk'
bad route-no-parent "parentRefs" "${url[@]}" --set httpRoute.enabled=true
bad ai-config-no-providers "ai.config needs providers" "${url[@]}" --set ai.enabled=true --set 'ai.config.allowedGroups={k9w:super-admin}'
bad ai-unknown-key "additional properties" "${url[@]}" --set ai.apiKey=x
bad ai-bad-secret-name "existingSecret" "${url[@]}" --set ai.existingSecret=Bad_Name
bad ai-bad-group "allowedGroups" "${url[@]}" --set 'ai.config.allowedGroups={editor}'
bad bad-duration "sessionIdleTimeout" "${url[@]}" --set auth.sessionIdleTimeout=30min
bad ai-bad-cidr "denyCidrs" "${url[@]}" --set 'ai.denyCidrs={nope}'
bad clusters-bad-cidr "allowCidrs" "${url[@]}" --set 'clusters.allowCidrs={nope}'
bad clusters-unknown-key "additional properties" "${url[@]}" --set clusters.mode=all
bad debug-bad-namespace "namespace" "${url[@]}" --set debug.node.namespace=Bad_NS
bad debug-bad-ttl "podTTL" "${url[@]}" --set debug.podTTL=forever
bad debug-unknown-key "additional properties" "${url[@]}" --set debug.extra=true
bad debug-image-pull-secret "additional properties" "${url[@]}" --set 'debug.images[0].image=busybox:1.36' --set 'debug.images[0].imagePullSecret=regcred'
bad debug-image-missing-ref "images" "${url[@]}" --set 'debug.images[0].description=tools'
bad debug-image-long-desc "images" "${url[@]}" --set 'debug.images[0].image=busybox:1.36' --set "debug.images[0].description=$(printf 'a%.0s' {1..81})"
bad debug-image-dup "duplicate image" "${url[@]}" --set 'debug.images={busybox:1.36,busybox:1.36}'
bad debug-clusters-bad-id "invalid propertyName" "${url[@]}" --set 'debug.clusters.Bad_ID.enabled=true'
bad debug-clusters-bad-ns "namespace" "${url[@]}" --set 'debug.clusters.prod.node.namespace=Bad_NS'
bad debug-clusters-unknown-key "additional properties" "${url[@]}" --set 'debug.clusters.prod.extra=true'
bad clusters-remote-default-id "/clusters/remote/0/id" "${url[@]}" --set 'clusters.remote[0].id=default' --set 'clusters.remote[0].existingSecret=s'
bad clusters-remote-bad-id "/clusters/remote/0/id" "${url[@]}" --set 'clusters.remote[0].id=Prod' --set 'clusters.remote[0].existingSecret=s'
bad clusters-remote-dup-id "duplicate cluster id" "${url[@]}" --set 'clusters.remote[0].id=prod' --set 'clusters.remote[0].existingSecret=s1' --set 'clusters.remote[1].id=prod' --set 'clusters.remote[1].existingSecret=s2'
bad clusters-remote-dup-name "displayName" "${url[@]}" --set 'clusters.remote[0].id=p1' --set 'clusters.remote[0].displayName=Prod' --set 'clusters.remote[0].existingSecret=s1' --set 'clusters.remote[1].id=p2' --set 'clusters.remote[1].displayName=prod' --set 'clusters.remote[1].existingSecret=s2'
bad clusters-remote-secret-and-inline "exclude each other" "${url[@]}" --set 'clusters.remote[0].id=p1' --set 'clusters.remote[0].existingSecret=s1' --set 'clusters.remote[0].server=https://x:6443' --set 'clusters.remote[0].token=tok'
bad clusters-remote-key-no-secret "require existingSecret" "${url[@]}" --set 'clusters.remote[0].id=p1' --set 'clusters.remote[0].server=https://x:6443' --set 'clusters.remote[0].tokenKey=tok'
bad clusters-remote-secret-server-no-key "requires tokenKey" "${url[@]}" --set 'clusters.remote[0].id=p1' --set 'clusters.remote[0].existingSecret=s1' --set 'clusters.remote[0].server=https://x:6443'
bad clusters-remote-kc-and-server "not both" "${url[@]}" --set 'clusters.remote[0].id=p1' --set 'clusters.remote[0].kubeconfig=kc' --set 'clusters.remote[0].server=https://x:6443'
bad clusters-remote-tok-and-cert "not both" "${url[@]}" --set 'clusters.remote[0].id=p1' --set 'clusters.remote[0].server=https://x:6443' --set 'clusters.remote[0].token=t' --set 'clusters.remote[0].clientCert=c' --set 'clusters.remote[0].clientKey=k'
bad clusters-remote-no-creds "requires kubeconfig, existingSecret, or server" "${url[@]}" --set 'clusters.remote[0].id=p1'
bad clusters-remote-unknown-key "additional properties" "${url[@]}" --set 'clusters.remote[0].id=p1' --set 'clusters.remote[0].extra=1'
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
bad tpl-clusters-default "reserved for the primary cluster" "${nos[@]}" "${url[@]}" --set 'clusters.remote[0].id=default' --set 'clusters.remote[0].existingSecret=s'
bad tpl-clusters-dup-id "duplicate cluster id" "${nos[@]}" "${url[@]}" --set 'clusters.remote[0].id=p1' --set 'clusters.remote[0].existingSecret=s1' --set 'clusters.remote[1].id=p1' --set 'clusters.remote[1].existingSecret=s2'
bad tpl-debug-clusters-bad-id "not a valid cluster id" "${nos[@]}" "${url[@]}" --set 'debug.clusters.Bad_ID.enabled=true'
bad tpl-debug-clusters-bad-ns "not a valid DNS-1123 namespace label" "${nos[@]}" "${url[@]}" --set 'debug.clusters.prod.node.namespace=Bad_NS'
bad metrics-remote-svc-auth "services/proxy" "${url[@]}" --set 'metrics.clusters.prod.url=http://prom.monitoring.svc:9090' --set 'metrics.clusters.prod.auth.type=bearer' --set 'metrics.clusters.prod.auth.secret=tok'
bad metrics-secretkey-no-secret "secretKey requires auth.existingSecret" "${url[@]}" --set 'metrics.clusters.default.url=http://prom:9090' --set 'metrics.clusters.default.auth.type=bearer' --set 'metrics.clusters.default.auth.secret=tok' --set 'metrics.clusters.default.auth.secretKey=k'
bad imagepullsecrets-string "imagePullSecrets" "${url[@]}" --set 'imagePullSecrets={corp-regcred}'
bad ai-env-k9w "env" "${url[@]}" --set ai.enabled=true --set 'ai.env[0].name=K9W_READ_ONLY' --set 'ai.env[0].value=false'
bad audit-webhook-token-no-url "require audit.webhook.url" "${url[@]}" --set audit.webhook.tokenSecret.name=hook
bad audit-webhook-ca-no-url "require audit.webhook.url" "${url[@]}" --set audit.webhook.caConfigMap=hook-ca
bad timezone-local "timezone" "${url[@]}" --set timezone=Local
bad timezone-space "timezone" "${url[@]}" --set 'timezone=Asia/Ho Chi Minh'
bad pod-seccomp-unconfined "seccompProfile" "${url[@]}" --set podSecurityContext.seccompProfile.type=Unconfined
bad pod-root-group "runAsGroup" "${url[@]}" --set podSecurityContext.runAsGroup=0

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
