#!/usr/bin/env bash
# Lints the Helm chart and the Kustomize overlays:
#   helm lint, helm template with several value sets, cases the schema or the
#   templates must refuse, and kubeconform on every rendered output.
# Needs helm, kubectl (kustomize) and go (kubeconform runs through `go run`).
# KUBE_VERSION selects the Kubernetes schemas (default 1.34.0).
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
chart="$root/deploy/helm/w9s"
kube_version="${KUBE_VERSION:-1.34.0}"
KUBECONFORM="go run github.com/yannh/kubeconform/cmd/kubeconform@v0.8.0"
# Gateway API CRD schemas (HTTPRoute) come from the community CRD catalog.
crd_schemas='https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json'

out="$(mktemp -d)"
trap 'rm -rf "$out"' EXIT
fail=0

url=(--set externalURL=https://w9s.example.com)

# name, helm args...
good() {
  local name="$1"
  shift
  if helm template w9s "$chart" -n w9s "$@" >"$out/$name.yaml" 2>"$out/$name.err"; then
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
  if helm template w9s "$chart" -n w9s "$@" >/dev/null 2>"$out/err"; then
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
helm lint --strict "$chart" --set externalURL=https://admin.example.com/a/w9s \
  --set ingress.enabled=true --set ingress.tls.secretName=tls >>"$out/lint" 2>&1 || { cat "$out/lint"; fail=1; }
[ "$fail" = 0 ] && echo "ok    lint"

echo "== render"
good defaults "${url[@]}"
good subpath --set externalURL=https://admin.example.com/a/w9s
good ingress-root "${url[@]}" --set ingress.enabled=true --set ingress.className=nginx --set ingress.tls.secretName=w9s-tls
good ingress-subpath --set externalURL=https://admin.example.com/a/w9s/ --set ingress.enabled=true --set ingress.tls.secretName=w9s-tls
good httproute --set externalURL=https://admin.example.com/m/w9s --set httpRoute.enabled=true \
  --set 'httpRoute.parentRefs[0].name=public' --set 'httpRoute.parentRefs[0].namespace=gateway-system'
good features "${url[@]}" --set features.exec=true --set features.readOnly=false --set auth.require2FA=false \
  --set execIdleTimeout=5m --set 'trustedProxies={10.244.0.0/16,10.0.0.1}'
good no-netpol-no-bindings "${url[@]}" --set networkPolicy.enabled=false --set rbac.createDefaultBindings=false
good netpol-locked "${url[@]}" --set 'networkPolicy.apiServer.cidrs={172.18.0.2/32}' \
  --set 'networkPolicy.ingressFrom[0].namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=envoy-gateway-system'
good digest "${url[@]}" --set image.digest=sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
good loopback-http --set externalURL=http://127.0.0.1:8080
good viewer-only "${url[@]}" --set 'auth.groups={w9s:viewer}'
ai=(--set ai.enabled=true --set ai.existingSecret=w9s-ai-keys
  --set 'ai.config.providers[0].id=claude' --set 'ai.config.providers[0].type=anthropic'
  --set 'ai.config.providers[0].apiKeyFile=/etc/w9s/ai/keys/anthropic'
  --set 'ai.config.providers[0].models[0].id=claude-opus-5-5')
good ai "${url[@]}" "${ai[@]}"
good ai-netpol "${url[@]}" "${ai[@]}" --set networkPolicy.ai.enabled=true --set 'networkPolicy.ai.to[0].ipBlock.cidr=203.0.113.0/24'

# Rendered facts the e2e relies on.
grep -q 'path: /a/w9s$' "$out/ingress-subpath.yaml" || { echo "FAIL  ingress-subpath: path /a/w9s missing"; fail=1; }
grep -q 'value: /m/w9s$' "$out/httproute.yaml" || { echo "FAIL  httproute: PathPrefix /m/w9s missing"; fail=1; }
if grep -v '^ *#' "$out"/ingress-*.yaml "$out/httproute.yaml" | grep -qiE 'rewrite|strip'; then
  echo "FAIL  a rewrite or strip setting was rendered"
  fail=1
fi
grep -q 'resourceNames:' "$out/defaults.yaml" || { echo "FAIL  impersonate ClusterRole has no resourceNames"; fail=1; }
if grep -q 'name: .*-editor' "$out/viewer-only.yaml"; then
  echo "FAIL  viewer-only: an editor binding was rendered"
  fail=1
fi

grep -q 'checksum/ai-config:' "$out/ai.yaml" || { echo "FAIL  ai: checksum annotation missing"; fail=1; }
if grep -q 'W9S_FEATURE_AI' "$out/defaults.yaml"; then
  echo "FAIL  defaults: the assistant is on"
  fail=1
fi

echo "== refuse"
bad empty-url "externalURL"
bad blank-url "externalURL" --set 'externalURL= '
bad http-url "externalURL" --set externalURL=http://w9s.example.com
bad ftp-url "externalURL" --set externalURL=ftp://w9s.example.com
bad dotdot-path "externalURL" --set externalURL=https://a.example.com/a/../w9s
bad dot-path "path segments" --set externalURL=https://a.example.com/a/./w9s
bad query-url "externalURL" --set 'externalURL=https://a.example.com/?x=1'
bad unknown-feature "features" "${url[@]}" --set features.shell=true
bad system-group "groups" "${url[@]}" --set 'auth.groups={w9s:viewer,system:masters}'
bad system-group-case "groups" "${url[@]}" --set 'auth.groups={SYSTEM:masters}'
bad comma-group "groups" "${url[@]}" --set 'auth.groups[0]=a\,b'
bad empty-groups "groups" "${url[@]}" --set 'auth.groups=null'
bad system-binding "system:masters" "${url[@]}" --set 'rbac.defaultBindings.system:masters=cluster-admin'
bad replicas "replicas" "${url[@]}" --set replicas=2
bad unknown-key "additional properties" "${url[@]}" --set foo=bar
bad ingress-no-tls "TLS is required" "${url[@]}" --set ingress.enabled=true
bad ingress-http "must be https" --set externalURL=http://localhost:8080 --set ingress.enabled=true --set ingress.tls.secretName=x
bad route-no-parent "parentRefs" "${url[@]}" --set httpRoute.enabled=true
bad ai-no-providers "ai.config.providers" "${url[@]}" --set ai.enabled=true
bad ai-unknown-key "additional properties" "${url[@]}" --set ai.apiKey=x
bad ai-bad-secret-name "existingSecret" "${url[@]}" --set ai.existingSecret=Bad_Name
bad ai-bad-group "allowedGroups" "${url[@]}" --set 'ai.config.allowedGroups={editor}'
bad bad-duration "sessionIdleTimeout" "${url[@]}" --set auth.sessionIdleTimeout=30min
bad trust-all "trustedProxies" "${url[@]}" --set 'trustedProxies={0.0.0.0/0}'
bad bad-digest "digest" "${url[@]}" --set image.digest=latest
bad writable-root "readOnlyRootFilesystem" "${url[@]}" --set securityContext.readOnlyRootFilesystem=false
bad priv-esc "allowPrivilegeEscalation" "${url[@]}" --set securityContext.allowPrivilegeEscalation=true
bad root-user "runAsNonRoot" "${url[@]}" --set podSecurityContext.runAsNonRoot=false
bad add-cap "capabilities" "${url[@]}" --set 'securityContext.capabilities.add={NET_ADMIN}'
# The templates refuse the same input when schema validation is skipped.
nos=(--skip-schema-validation)
bad tpl-empty-url "externalURL is required" "${nos[@]}"
bad tpl-http-url "use https" "${nos[@]}" --set externalURL=http://w9s.example.com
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
