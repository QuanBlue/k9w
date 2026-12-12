#!/usr/bin/env bash
# Sets up everything hack/capture-shots.mjs needs, takes the screenshots, and removes it all.
#
#   SHOTS_KUBECONFIG=/path/to/kind.kubeconfig hack/capture-shots.sh all      up, shoot, down
#   hack/capture-shots.sh up | shoot [warm|site|gif|all] | down            the steps one by one
#
# "all" takes about half an hour: before the pictures, "shoot warm" records the header's CPU
# and memory history for 17 minutes (SHOTS_WARM_MINUTES), so that its graphs are full.
#
# It needs a kind cluster with metrics-server (hack/metrics-server.sh) and NO namespaces "shop",
# "billing", "media" or "observability": it creates them (hack/shots/demo.yaml, overview.yaml and
# two Helm releases) and deletes them in "down", with every other object it made. A cluster with
# worker nodes gives the overview more to show. The binary is not built here (make build first).
# Tools: kubectl, helm, node, Playwright (npm ci in hack/e2e, or SHOTS_PLAYWRIGHT=<dir that has
# node_modules/playwright>), ImageMagick "convert" with WebP and GIF support. Chromium may need
# extra shared libraries; point LD_LIBRARY_PATH at them.
#
# Env: SHOTS_KUBECONFIG         kubeconfig of the demo cluster (required for "up")
#      SHOTS_REMOTE_KUBECONFIG  a second kind cluster, shown as "staging" in the cluster shots
#                             (required for the cluster shots). Two namespaces and a
#                             ServiceAccount that may not impersonate are created on it, for
#                             the shared-identity cluster "lab"; "down" removes them.
#      SHOTS_BIN                the binary (default bin/k9w)
#      SHOTS_WORK             scratch directory (default /tmp/k9w-shots); removed by "down"
#      SHOTS_REWRITE          "from=to,..." text replaced in API answers, for node names
#      ONLY                   comma-separated image names, to retake just those
#      SHOTS_WARM_MINUTES     how long "warm" records (17)
set -euo pipefail
umask 077

# k9w reads K9W_* variables as flags: none from the caller may reach the demo servers.
for v in "${!K9W_@}"; do unset "$v"; done

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
work="${SHOTS_WORK:-/tmp/k9w-shots}"
bin="${SHOTS_BIN:-$root/bin/k9w}"
dev_port=18200 local_port=18210 ai_port=18220 model_port=18240
kc() { kubectl --kubeconfig "$work/local/kubeconfig" "$@"; }

# copy_kubeconfig SOURCE TARGET NAME: a private copy whose context, cluster and user are NAME.
copy_kubeconfig() {
  local old
  old="$(kubectl --kubeconfig "$1" config current-context)"
  kubectl --kubeconfig "$1" config view --raw --minify --flatten | sed -E "s/^([ -]*(name|cluster|user|current-context): )$old\$/\1$3/" >"$2"
}

start() { # name, directory, command...
  local name="$1" dir="$2"
  shift 2
  (cd "$dir" && exec setsid nohup "$@" >"$work/$name.log" 2>&1) &
  echo $! >"$work/$name.pid"
}

wait_url() { # url, name
  for _ in $(seq 100); do
    curl -sf -o /dev/null "$1" && return 0
    sleep 0.1
  done
  echo "error: $2 did not start:" >&2
  cat "$work/$2.log" >&2
  return 1
}

up() {
  [ -n "${SHOTS_KUBECONFIG:-}" ] || { echo "error: set SHOTS_KUBECONFIG" >&2; exit 1; }
  [ -x "$bin" ] || { echo "error: $bin not found; run make build" >&2; exit 1; }
  [ ! -e "$work/local" ] || { echo "error: $work is in use; run '$0 down' first" >&2; exit 1; }
  local p
  for p in $dev_port $local_port $ai_port $model_port; do
    if (exec 3<>"/dev/tcp/127.0.0.1/$p") 2>/dev/null; then echo "error: port $p is in use" >&2; exit 1; fi
  done
  mkdir -p "$work/local"
  copy_kubeconfig "$SHOTS_KUBECONFIG" "$work/local/kubeconfig" kind-k9w-dev
  [[ "$(kubectl --kubeconfig "$SHOTS_KUBECONFIG" config current-context)" == kind-* ]] || { echo "error: not a kind cluster" >&2; exit 1; }
  if [ -n "${SHOTS_REMOTE_KUBECONFIG:-}" ]; then copy_kubeconfig "$SHOTS_REMOTE_KUBECONFIG" "$work/staging.kubeconfig" staging; fi
  cp "$bin" "$work/k9w" && chmod 700 "$work/k9w"
  cp "$root/hack/shots/model.mjs" "$work/model.mjs"

  echo "== demo objects"
  local n
  for n in shop billing media observability; do
    if kc get namespace "$n" >/dev/null 2>&1; then echo "error: namespace $n exists already; not touching it" >&2; exit 1; fi
  done
  touch "$work/created-shop"
  kc create -f "$root/hack/shots/demo.yaml" >/dev/null 2>&1 || kc create -f "$root/hack/shots/demo.yaml"
  kc apply --server-side --field-manager=k9w -f "$root/hack/shots/payments-sync-config.yaml" >/dev/null
  kc apply -f "$root/hack/shots/overview.yaml" >/dev/null
  [ ! -f "$work/staging.kubeconfig" ] || shared_identity
  # Local mode impersonates the k9w groups: bind the ones nobody has bound yet.
  : >"$work/created-bindings"
  local pair group role bound
  bound="$(kc get clusterrolebindings -o jsonpath='{range .items[*].subjects[*]}{.name}{"\n"}{end}')"
  # k9w impersonates k9w:admin for the super-admins' row; the Users section looks for a binding
  # of the group's own name, k9w:super-admin, so that one is bound too.
  for pair in viewer:view editor:edit admin:cluster-admin super-admin:cluster-admin; do
    group="k9w:${pair%%:*}" role="${pair#*:}"
    grep -qxF "$group" <<<"$bound" && continue
    kc create clusterrolebinding "k9w-demo-${pair%%:*}" --clusterrole="$role" --group="$group" >/dev/null
    echo "k9w-demo-${pair%%:*}" >>"$work/created-bindings"
  done
  local h=(helm --kubeconfig "$work/local/kubeconfig" -n shop) chart="$root/hack/shots/chart"
  "${h[@]}" install storefront-config "$chart" >/dev/null
  "${h[@]}" install feature-flags "$chart" --set banner="Flags for the demo" >/dev/null
  sleep 20
  "${h[@]}" upgrade storefront-config "$chart" --set banner="Autumn sale" >/dev/null
  sleep 20
  "${h[@]}" upgrade storefront-config "$chart" --set banner="Autumn sale" --set freeShippingFrom=30 >/dev/null
  "${h[@]}" upgrade feature-flags "$chart" --set banner="Flags for the demo" --set checkoutTimeoutSeconds=15 >/dev/null
  sleep 20
  "${h[@]}" rollback storefront-config 2 >/dev/null
  "${h[@]}" upgrade storefront-config "$chart" --set banner="Winter sale" --set freeShippingFrom=40 >/dev/null
  local d
  for d in api checkout mailer search web worker; do kc -n shop rollout status "deploy/$d" --timeout=240s >/dev/null; done
  kc -n shop wait --for=condition=Ready pod/toolbox --timeout=120s >/dev/null
  for d in billing/invoices media/transcoder observability/collector; do
    kc -n "${d%/*}" rollout status "deploy/${d#*/}" --timeout=240s >/dev/null
  done

  echo "== servers"
  cat >"$work/ai.yaml" <<EOF
providers:
  - id: local
    type: openai
    baseURL: http://127.0.0.1:$model_port/v1
    allowInsecure: true
    models:
      - {id: local-model, label: "Local model"}
EOF
  start model "$work" env SHOTS_MODEL_PORT=$model_port SHOTS_MODEL_LOG="$work/model-requests.jsonl" "$(command -v node)" "$work/model.mjs"
  start dev "$work/local" "$work/k9w" serve --listen "127.0.0.1:$dev_port" --dev-kubeconfig="$work/local/kubeconfig" --read-only=false --feature-exec --feature-debug --debug-node-enabled
  start ai "$work/local" "$work/k9w" serve --listen "127.0.0.1:$ai_port" --dev-kubeconfig="$work/local/kubeconfig" --read-only=false --feature-ai --ai-config "$work/ai.yaml"
  # Local accounts. Relative paths, so the admin console shows no directory of this machine.
  : >"$work/passwords"
  local u name groups pw g
  for u in admin:k9w:super-admin demo-editor:k9w:editor demo-viewer:k9w:viewer demo-oncall:k9w:editor,k9w:viewer demo-auditor:k9w:viewer; do
    name="${u%%:*}" groups="${u#*:}"
    pw="demo-$(head -c 18 /dev/urandom | base64 | tr -d '/+=')"
    local args=()
    for g in ${groups//,/ }; do args+=(--group "$g"); done
    (cd "$work/local" && printf '%s\n' "$pw" | "$work/k9w" user add "$name" "${args[@]}" --password --users-file users.json >/dev/null)
    echo "$name $pw" >>"$work/passwords"
  done
  # Who may use k9w's own cluster, besides the super-admins (set before the server starts).
  (cd "$work/local" && printf '%s' '[{"subject":"group","name":"k9w:editor","role":"editor","namespaces":[]},{"subject":"group","name":"k9w:viewer","role":"viewer","namespaces":[]}]' |
    "$work/k9w" cluster access default --set - --users-file users.json >/dev/null)
  start local "$work/local" "$work/k9w" serve --listen "127.0.0.1:$local_port" --external-url "http://127.0.0.1:$local_port" \
    --kubeconfig kubeconfig --users-file users.json --read-only=false --feature-exec --feature-debug --debug-node-enabled --feature-ai
  wait_url "http://127.0.0.1:$model_port/v1/models" model
  wait_url "http://127.0.0.1:$dev_port/healthz" dev
  wait_url "http://127.0.0.1:$ai_port/healthz" ai
  wait_url "http://127.0.0.1:$local_port/healthz" local
  echo "ready; metrics need a minute before CPU and MEM show"
}

# A kubeconfig of the second cluster that may not impersonate: edit in "preview", view in
# "docs-site", and the namespace list. k9w serves such a cluster with a shared identity.
shared_identity() {
  local k=(kubectl --kubeconfig "$work/staging.kubeconfig") n
  for n in preview docs-site; do
    if "${k[@]}" get namespace "$n" >/dev/null 2>&1; then echo "error: namespace $n exists on the second cluster; not touching it" >&2; exit 1; fi
  done
  touch "$work/created-shared"
  "${k[@]}" create namespace preview >/dev/null
  "${k[@]}" create namespace docs-site >/dev/null
  "${k[@]}" -n preview create serviceaccount k9w-shared >/dev/null
  "${k[@]}" -n preview create rolebinding k9w-demo-shared-edit --clusterrole=edit --serviceaccount=preview:k9w-shared >/dev/null
  "${k[@]}" -n docs-site create rolebinding k9w-demo-shared-view --clusterrole=view --serviceaccount=preview:k9w-shared >/dev/null
  "${k[@]}" create clusterrole k9w-demo-nslist --verb=get,list,watch --resource=namespaces >/dev/null
  "${k[@]}" create clusterrolebinding k9w-demo-nslist --clusterrole=k9w-demo-nslist --serviceaccount=preview:k9w-shared >/dev/null
  cat >"$work/shared.kubeconfig" <<EOF
apiVersion: v1
kind: Config
clusters:
- name: lab
  cluster:
    server: $("${k[@]}" config view --raw --minify -o jsonpath='{.clusters[0].cluster.server}')
    certificate-authority-data: $("${k[@]}" config view --raw --minify -o jsonpath='{.clusters[0].cluster.certificate-authority-data}')
contexts:
- name: lab
  context: {cluster: lab, user: lab, namespace: preview}
current-context: lab
users:
- name: lab
  user: {token: $("${k[@]}" -n preview create token k9w-shared --duration=24h)}
EOF
}

shoot() {
  SHOTS_WORK="$work" K9W_URL="http://127.0.0.1:$dev_port" K9W_AI_URL="http://127.0.0.1:$ai_port" \
    K9W_LOCAL_URL="http://127.0.0.1:$local_port" node "$root/hack/capture-shots.mjs" "${1:-all}"
}

down() {
  [ -d "$work" ] || return 0
  local name pid
  for name in dev ai local model; do
    [ -f "$work/$name.pid" ] || continue
    pid="$(cat "$work/$name.pid")"
    # Only a process that is still ours (its command line names the scratch directory or port).
    if tr '\0' ' ' <"/proc/$pid/cmdline" 2>/dev/null | grep -qE "$work/(k9w|model.mjs)"; then kill "$pid" || true; fi
  done
  if [ -f "$work/local/kubeconfig" ]; then
    if [ -f "$work/created-shop" ]; then kc delete namespace shop billing media observability --ignore-not-found --timeout=180s; fi
    if [ -f "$work/created-bindings" ]; then
      while read -r name; do kc delete clusterrolebinding "$name" --ignore-not-found; done <"$work/created-bindings"
    fi
  fi
  if [ -f "$work/created-shared" ]; then
    local k=(kubectl --kubeconfig "$work/staging.kubeconfig")
    "${k[@]}" delete clusterrolebinding k9w-demo-nslist --ignore-not-found
    "${k[@]}" delete clusterrole k9w-demo-nslist --ignore-not-found
    "${k[@]}" delete namespace preview docs-site --ignore-not-found --timeout=180s
  fi
  rm -rf "$work"
}

# Braces and "exit": bash reads all of this before it runs it, so editing the file during a
# long run cannot make it execute a stray tail.
{
case "${1:-}" in
  up) up ;;
  shoot) shoot "${2:-all}" ;;
  down) down ;;
  all)
    trap down EXIT
    up
    sleep 60
    shoot warm
    shoot all
    ;;
  *) echo "usage: $0 up | shoot [warm|site|gif|all] | down | all" >&2; exit 2 ;;
esac
exit
}
