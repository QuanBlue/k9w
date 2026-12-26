#!/usr/bin/env bash
# Browser e2e: the real k9w binary against a kind cluster, in dev mode (with
# and without --feature-exec, with the write actions and with port forwarding) and in
# local mode (read-only, with the write actions, with port forwarding, with passkeys). Usage:
#   hack/e2e/run.sh [dev-exec|dev-noexec|dev-write|local|local-write|dev-pf|local-pf|local-debug|local-passkey|local-backup|dev-ai|dev-ai-readonly|local-ai|local-ai-console|local-mm|local-traffic|local-security|local-webkit|local-authz|alertmanager ...]
#   (default: all but alertmanager, local-webkit, which needs WebKit: npx playwright install webkit, and local-authz, which needs E2E_SECOND_KUBECONFIG). The AI modes start hack/e2e/fake-llm.mjs, a scripted model
#   provider, on a free port and point a temporary --ai-config at it (local-ai-console: none, the console sets the providers). local-backup starts
#   hack/e2e/fake-s3.mjs, a scripted S3-compatible storage, for the scheduled backups, and the
#   scripted model provider too (stored AI conversations to leave out of a backup or keep).
#   local-mm starts hack/e2e/fake-mm.mjs (a scripted Mattermost-compatible API v4 REST+WebSocket
#   server) and fake-llm.mjs for channel alerts, assistant answers, and DM pairing.
#   alertmanager (opt-in, not in the default list; local-alertmanager.spec.mjs) runs k9w as an
#   Alertmanager against real tools: Prometheus, vmalert and VictoriaMetrics in the kind cluster
#   (namespace k9w-e2e-am, hack/e2e/am-fixtures.mjs), amtool, Grafana and Karma (docker, host
#   network), and hack/e2e/fake-hook.mjs as the webhook receiver. It needs docker, network access for
#   the first pull of the pinned images, and go (amtool v0.35.1 is installed into the run's directory).
# Env: E2E_KUBECONFIG (default $KUBECONFIG or ~/.kube/config), E2E_PORT (8080),
#      E2E_BIN (bin/k9w), E2E_SHOTS (screenshot dir, /tmp),
#      E2E_PATH (base path to serve under, e.g. /a/k9w; default the root).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "$here/../.." && pwd)"
export E2E_KUBECONFIG="${E2E_KUBECONFIG:-${KUBECONFIG:-$HOME/.kube/config}}"
port="${E2E_PORT:-8080}"
bin="${E2E_BIN:-$root/bin/k9w}"
export E2E_PATH="${E2E_PATH:-}"
export E2E_ORIGIN="http://127.0.0.1:$port"
export E2E_BASE="$E2E_ORIGIN$E2E_PATH"
export E2E_SHOTS="${E2E_SHOTS:-/tmp}"
modes=("$@")
[ ${#modes[@]} -gt 0 ] || modes=(dev-exec dev-noexec dev-write local local-write dev-pf local-pf local-debug local-passkey local-backup dev-ai dev-ai-readonly local-ai local-ai-console local-mm local-traffic local-security)

kc() { kubectl --kubeconfig "$E2E_KUBECONFIG" "$@"; }

# The fixtures bind k9w:admin to cluster-admin: refuse anything but kind.
ctx="$(kc config current-context)"
if [[ "$ctx" != kind-* && "${E2E_ALLOW_ANY_CLUSTER:-}" != 1 ]]; then
  echo "error: current context '$ctx' is not a kind cluster; set E2E_ALLOW_ANY_CLUSTER=1 to override" >&2
  exit 1
fi
[ -x "$bin" ] || { echo "error: $bin not found; run make build" >&2; exit 1; }
if curl -s -o /dev/null "$E2E_ORIGIN/healthz"; then
  echo "error: something already listens on port $port" >&2
  exit 1
fi

echo "== fixtures"
apply_fixtures() { # kubeconfig
  local k=(kubectl --kubeconfig "$1")
  # On a new cluster the first apply fails at the custom resource: its CRD, applied by the
  # same command, is not served yet. The second apply, after the wait, reports real errors.
  "${k[@]}" apply -f "$here/fixtures.yaml" >/dev/null 2>&1 || true
  "${k[@]}" wait --for=condition=Established crd/crontabs.stable.example.com crd/widgets.stable.example.com --timeout=60s >/dev/null
  "${k[@]}" apply -f "$here/fixtures.yaml" >/dev/null
}
# A restart of the node restarts every container, and the previous logs of "restarted" are then
# not those of its first run any more: delete it, so that the apply starts it over.
n="$(kc -n k9w-e2e get pod restarted -o jsonpath='{.status.containerStatuses[0].restartCount}' 2>/dev/null || true)"
[ "${n:-0}" -le 1 ] || kc -n k9w-e2e delete pod restarted >/dev/null
apply_fixtures "$E2E_KUBECONFIG"
if [ -n "${E2E_SECOND_KUBECONFIG:-}" ]; then
  # A second cluster for the multi-cluster flow (the primary cannot be added under an alias).
  export E2E_SECOND_KUBECONFIG
  apply_fixtures "$E2E_SECOND_KUBECONFIG"
  kubectl --kubeconfig "$E2E_SECOND_KUBECONFIG" -n k9w-e2e wait --for=condition=Ready pod/multi --timeout=180s >/dev/null
fi
kc -n k9w-e2e wait --for=condition=Ready pod/multi pod/noshell --timeout=180s >/dev/null
kc -n k9w-e2e rollout status deploy/web --timeout=180s >/dev/null
kc -n k9w-e2e rollout status deploy/scaler --timeout=180s >/dev/null
kc -n k9w-e2e rollout status deploy/chatter --timeout=180s >/dev/null
kc apply -f - >/dev/null <<'WIDGET'
apiVersion: stable.example.com/v1
kind: Widget
metadata: {name: w1, namespace: k9w-e2e}
spec: {replicas: 1}
WIDGET
# Volume statistics fixtures, in their own namespace (the object counts of k9w-e2e stay as they are):
# first the pod that creates the host directories, then the volumes and the pod that mounts them.
kc apply -f "$here/fixtures-volumes.yaml" -l 'k9w-e2e-phase!=use' >/dev/null
kc -n k9w-e2e-vol wait --for=condition=Ready pod/volprep --timeout=180s >/dev/null
kc apply -f "$here/fixtures-volumes.yaml" >/dev/null
kc -n k9w-e2e-vol wait --for=condition=Ready pod/volpod --timeout=180s >/dev/null
kc wait --for=jsonpath='{.status.phase}'=Bound pv/k9w-e2e-local pv/k9w-e2e-hostpath --timeout=60s >/dev/null
kc wait --for=jsonpath='{.status.phase}'=Available pv/k9w-e2e-free --timeout=60s >/dev/null

# wait_for <seconds> <what> <command...>: runs the command every 2 s until it succeeds.
wait_for() {
  local end=$((SECONDS + $1)) what="$2"
  shift 2
  until "$@"; do
    if [ "$SECONDS" -ge "$end" ]; then
      echo "error: timed out waiting for $what" >&2
      return 1
    fi
    sleep 2
  done
}
# The kubelet computes the statistics of a new volume within a minute (read here through the API server's
# node proxy with the admin kubeconfig of the test; k9w itself never uses it).
volnode="$(kc -n k9w-e2e-vol get pod volpod -o jsonpath='{.spec.nodeName}')"
volume_stats() { kc get --raw "/api/v1/nodes/$volnode/proxy/stats/summary" 2>/dev/null | grep 'local-claim' >/dev/null; }
wait_for 120 "the kubelet statistics of the volume fixtures" volume_stats
# restarted must be on its second run (it has previous logs), crashy must have crashed once.
crashed() {
  local r c
  r="$(kc -n k9w-e2e get pod restarted -o jsonpath='{.status.containerStatuses[0].restartCount}/{.status.containerStatuses[0].ready}')"
  c="$(kc -n k9w-e2e get pod crashy -o jsonpath='{.status.containerStatuses[0].restartCount}')"
  [ "$r" = 1/true ] && [ "${c:-0}" -ge 1 ]
}
wait_for 180 "the pods restarted (ready, restarted once) and crashy (crashed)" crashed

# Helm releases for the Helm specs, from the local chart (no network): k9w-hello
# has two revisions (the first has the fake password), k9w-second has one. The
# specs roll back and uninstall them, so every mode starts from a fresh install.
helm_fixtures() {
  command -v helm >/dev/null || { echo "error: helm not found (needed for the Helm e2e fixtures)" >&2; return 1; }
  local h=(helm --kubeconfig "$E2E_KUBECONFIG" -n k9w-e2e)
  "${h[@]}" uninstall k9w-hello k9w-second >/dev/null 2>&1 || true
  "${h[@]}" install k9w-hello "$here/charts/hello" --set password=e2e-helm-pw-Hx4Kp >/dev/null
  "${h[@]}" upgrade k9w-hello "$here/charts/hello" --reuse-values --set greeting=hello-again >/dev/null
  "${h[@]}" install k9w-second "$here/charts/hello" --set replicas=2 >/dev/null
}

# The pod and Service of the port forwarding specs, in their own namespace.
pf_fixtures() {
  kc apply -f "$here/fixtures-pf.yaml" >/dev/null
  kc -n k9w-e2e-pf wait --for=condition=Ready pod/pf-web --timeout=180s >/dev/null
}

# Debug containers fixtures (local-debug): no-shell pause pod in k9w-e2e-debug
# plus busybox:1.36 loaded into kind so debug containers need no internet.
debug_fixtures() {
  local cluster="${ctx#kind-}"
  if [[ "$ctx" == kind-* ]] && command -v docker >/dev/null && command -v kind >/dev/null; then
    if ! docker exec "$cluster-control-plane" crictl images 2>/dev/null | grep -qE 'busybox[[:space:]]+1\.36([[:space:]]|$)'; then
      docker image inspect busybox:1.36 >/dev/null 2>&1 || docker pull busybox:1.36 >/dev/null
      kind load docker-image busybox:1.36 --name "$cluster" >/dev/null
    fi
  fi
  kc apply -f "$here/fixtures-debug.yaml" >/dev/null
  kc -n k9w-e2e-debug delete pod noshell-dbg --ignore-not-found --wait=true >/dev/null
  kc -n k9w-e2e-debug delete pod -l k9w.io/debug --ignore-not-found --wait=true >/dev/null
  kc -n default delete pod -l k9w.io/debug --ignore-not-found --wait=true >/dev/null
  kc apply -f "$here/fixtures-debug.yaml" >/dev/null
  kc -n k9w-e2e-debug wait --for=condition=Ready pod/noshell-dbg --timeout=180s >/dev/null
}

results="${E2E_RESULTS:-$here/test-results}"
# The server's data directory lives here, and every write to it is an fsync. On a busy disk one
# fsync can take over 10 s, which fails the specs' timeouts: use memory where there is some.
if [ -z "${TMPDIR:-}" ] && [ -d /dev/shm ] && [ -w /dev/shm ]; then
  work="$(mktemp -d -p /dev/shm k9w-e2e.XXXXXX)"
else
  work="$(mktemp -d)"
fi
server=""
# A spec may restart the server (restart.sh, E2E_RESTART): the new process is not a child of this
# shell, and its pid is in this file.
export E2E_SERVER_PIDFILE="$work/server.pid" E2E_SERVER_CMD="$work/server.cmd" E2E_RESTART="$here/restart.sh"
stop_server() {
  local p=""
  [ -s "$E2E_SERVER_PIDFILE" ] && p="$(cat "$E2E_SERVER_PIDFILE")"
  if [ -n "$server" ]; then
    kill "$server" 2>/dev/null || true
    wait "$server" 2>/dev/null || true
  fi
  if [ -n "$p" ] && [ "$p" != "$server" ]; then
    kill "$p" 2>/dev/null || true
    for _ in $(seq 200); do
      kill -0 "$p" 2>/dev/null || break
      sleep 0.05
    done
  fi
  rm -f "$E2E_SERVER_PIDFILE"
  server=""
}
fake=""
fakeprom=""
fakes3=""
fakemm=""
fakehook=""
stop_fake() {
  if [ -n "$fakehook" ]; then
    kill "$fakehook" 2>/dev/null || true
    wait "$fakehook" 2>/dev/null || true
    fakehook=""
  fi
  if [ -n "$fakemm" ]; then
    kill "$fakemm" 2>/dev/null || true
    wait "$fakemm" 2>/dev/null || true
    fakemm=""
  fi
  if [ -n "$fakes3" ]; then
    kill "$fakes3" 2>/dev/null || true
    wait "$fakes3" 2>/dev/null || true
    fakes3=""
  fi
  if [ -n "$fake" ]; then
    kill "$fake" 2>/dev/null || true
    wait "$fake" 2>/dev/null || true
    fake=""
  fi
  if [ -n "$fakeprom" ]; then
    kill "$fakeprom" 2>/dev/null || true
    wait "$fakeprom" 2>/dev/null || true
    fakeprom=""
  fi
}
current="" # the mode that is running
stop_alertmanager() {
  [ "$current" = alertmanager ] || return 0
  docker rm -f "$E2E_AM_GRAFANA" "$E2E_AM_KARMA" >/dev/null 2>&1 || true
  kc delete ns k9w-e2e-am --ignore-not-found --wait=true --timeout=120s >/dev/null 2>&1 || true
  current=""
}
cleanup() {
  # An interrupted run (a step timeout in CI, Ctrl-c) keeps the server output too.
  [ -z "$current" ] || keep_logs "$current" 2>/dev/null || true
  stop_server
  stop_fake
  stop_alertmanager
  rm -rf "$work" # the users file, keys file, AI config and server logs
}
trap cleanup EXIT

start_server() { # name, args...
  local name="$1"
  shift
  printf '%q ' "$bin" serve --listen "127.0.0.1:$port" --external-url "$E2E_BASE" "$@" >"$E2E_SERVER_CMD"
  "$bin" serve --listen "127.0.0.1:$port" --external-url "$E2E_BASE" "$@" >"$work/$name.log" 2>&1 &
  server=$!
  echo "$server" >"$E2E_SERVER_PIDFILE"
  for _ in $(seq 100); do
    if curl -sf -o /dev/null "$E2E_BASE/healthz"; then
      # Another server on the port would answer too: ours must be alive after a moment (it exits at
      # once when it cannot listen), or the specs would run against that other server.
      sleep 0.3
      kill -0 "$server" 2>/dev/null && return 0
      break
    fi
    kill -0 "$server" 2>/dev/null || break
    sleep 0.1
  done
  echo "error: server ($name) did not start (or the port is taken by another server):" >&2
  cat "$work/$name.log" >&2
  keep_logs "$name"
  return 1
}

# A failed mode keeps its server output (and the fake servers' in the AI modes) next to the
# traces: $work is removed on exit. CI uploads the directory.
keep_logs() { # mode
  mkdir -p "$results/$1"
  cp "$work/$1.log" "$results/$1/server.log"
  case "$1" in
    *-ai*) cp "$work/fake.log" "$work/fakeprom.log" "$results/$1/" 2>/dev/null || true ;;
    local-backup) cp "$work/fakes3.log" "$work/fake.log" "$work/fakeprom.log" "$results/$1/" 2>/dev/null || true ;;
    local-traffic) cp "$work/fakeprom.log" "$results/$1/" 2>/dev/null || true ;;
    local-mm) cp "$work/fakemm.log" "$work/fake.log" "$work/fakeprom.log" "$results/$1/" 2>/dev/null || true ;;
    alertmanager)
      cp "$work/fakehook.log" "$results/$1/" 2>/dev/null || true
      # What the senders say about k9w (Prometheus: 401 and the like), for a failed run.
      for d in prom-push prom-bad vmalert; do
        kc -n k9w-e2e-am logs "deploy/$d" --tail=200 >"$results/$1/$d.log" 2>&1 || true
      done
      ;;
  esac
}

# The alertmanager mode: the pinned images in the node (docker pull with a credential-free config, then
# an import into containerd; kind load does not work on every node image), amtool v0.35.1, the webhook
# echo server, and the address of the host for the pods (the docker network's gateway).
am_images() {
  local node="${ctx#kind-}-control-plane" img
  for img in docker.io/prom/prometheus:v3.5.0 docker.io/victoriametrics/vmalert:v1.131.0 docker.io/victoriametrics/victoria-metrics:v1.131.0; do
    docker exec "$node" crictl inspecti "$img" >/dev/null 2>&1 && continue
    docker image inspect "$img" >/dev/null 2>&1 || docker pull "$img" >/dev/null || return 1
    docker save "$img" | docker exec -i "$node" ctr --namespace=k8s.io images import --digests - >/dev/null || return 1
  done
  # Grafana and Karma run in docker next to k9w (host network), not in the cluster.
  for img in docker.io/grafana/grafana:12.1.0 ghcr.io/prymitive/karma:v0.121; do
    docker image inspect "$img" >/dev/null 2>&1 || docker pull "$img" >/dev/null || return 1
  done
}
start_fake_hook() {
  rm -f "$work/fakehook.port"
  FAKE_HOOK_PORT=0 FAKE_HOOK_PORT_FILE="$work/fakehook.port" node "$here/fake-hook.mjs" >"$work/fakehook.log" 2>&1 &
  fakehook=$!
  for _ in $(seq 100); do
    [ -s "$work/fakehook.port" ] && break
    kill -0 "$fakehook" 2>/dev/null || { echo "error: fake webhook server did not start:" >&2; cat "$work/fakehook.log" >&2; return 1; }
    sleep 0.1
  done
  [ -s "$work/fakehook.port" ] || { echo "error: webhook server did not publish a port" >&2; return 1; }
  export E2E_FAKE_HOOK="http://127.0.0.1:$(cat "$work/fakehook.port")"
}

# The scripted Prometheus (fake-prom.mjs) on a free port. Sets E2E_FAKE_PROM (its URL).
start_fake_prom() {
  rm -f "$work/fakeprom.port"
  FAKE_PROM_PORT=0 FAKE_PROM_PORT_FILE="$work/fakeprom.port" node "$here/fake-prom.mjs" >"$work/fakeprom.log" 2>&1 &
  fakeprom=$!
  for _ in $(seq 100); do
    [ -s "$work/fakeprom.port" ] && break
    kill -0 "$fakeprom" 2>/dev/null || { echo "error: fake Prometheus did not start:" >&2; cat "$work/fakeprom.log" >&2; return 1; }
    sleep 0.1
  done
  export E2E_FAKE_PROM="http://127.0.0.1:$(cat "$work/fakeprom.port")"
}

# The scripted model provider on a free port, and an --ai-config with two models that
# points at it (no API key), and a fake Prometheus (E2E_FAKE_PROM, fake-prom.mjs) as its metrics source. Sets E2E_FAKE_LLM (its base URL) and ai_config.
ai_config=""
start_fake() {
  rm -f "$work/fake.port"
  FAKE_LLM_PORT=0 FAKE_LLM_PORT_FILE="$work/fake.port" node "$here/fake-llm.mjs" >"$work/fake.log" 2>&1 &
  fake=$!
  for _ in $(seq 100); do
    [ -s "$work/fake.port" ] && break
    kill -0 "$fake" 2>/dev/null || { echo "error: fake model server did not start:" >&2; cat "$work/fake.log" >&2; return 1; }
    sleep 0.1
  done
  export E2E_FAKE_LLM="http://127.0.0.1:$(cat "$work/fake.port")"
  start_fake_prom
  ai_config="$work/ai.yaml"
  cat >"$ai_config" <<AICONF
providers:
  - id: fake
    type: openai
    baseURL: $E2E_FAKE_LLM/v1
    allowInsecure: true
    models:
      - {id: fake-small, label: "Fake Small"}
      - {id: fake-large, label: "Fake Large"}
# The specs make many turns a minute; the default per-user limits would refuse them.
limits: {requestsPerMinute: 0, tokensPerDay: 0}
# The assistant reads metrics from the scripted Prometheus (loopback is allowed outside a cluster).
metrics:
  prometheus:
    url: $E2E_FAKE_PROM
AICONF
}

# The scripted S3-compatible storage (fake-s3.mjs) on a free port, a credentials directory for it, and
# two age identities (one the backups are encrypted to, one that opens nothing). Sets E2E_FAKE_S3 (its
# URL), E2E_S3_BUCKET, E2E_S3_SECRET, E2E_BACKUP_IDENTITY and E2E_BACKUP_WRONG_IDENTITY (files), and
# s3_flags: the serve flags of the scheduled backups. The secrets go on the leak list: the server's
# output must never hold them.
s3_flags=()
start_fake_s3() {
  local d="$work/s3" pub
  mkdir -p "$d/creds"
  rm -f "$d/fake.port"
  FAKE_S3_PORT=0 FAKE_S3_PORT_FILE="$d/fake.port" FAKE_S3_BUCKET=k9w-e2e-backups FAKE_S3_ACCESS_KEY=e2e-access-key node "$here/fake-s3.mjs" >"$work/fakes3.log" 2>&1 &
  fakes3=$!
  for _ in $(seq 100); do
    [ -s "$d/fake.port" ] && break
    kill -0 "$fakes3" 2>/dev/null || { echo "error: fake object storage did not start:" >&2; cat "$work/fakes3.log" >&2; return 1; }
    sleep 0.1
  done
  export E2E_FAKE_S3="http://127.0.0.1:$(cat "$d/fake.port")" E2E_S3_BUCKET=k9w-e2e-backups
  E2E_S3_SECRET="e2e-s3-secret-$(pw)"
  export E2E_S3_SECRET
  printf '%s' e2e-access-key >"$d/creds/access-key-id"
  printf '%s' "$E2E_S3_SECRET" >"$d/creds/secret-access-key"
  "$bin" backup keygen --out "$d/identity.txt" 2>/dev/null
  "$bin" backup keygen --out "$d/identity-other.txt" 2>/dev/null
  export E2E_BACKUP_IDENTITY="$d/identity.txt" E2E_BACKUP_WRONG_IDENTITY="$d/identity-other.txt"
  pub="$(sed -n 's/^# public key: //p' "$d/identity.txt")"
  LEAKS+=("$E2E_S3_SECRET" "$(grep '^AGE-SECRET-KEY-1' "$d/identity.txt")" "$(grep '^AGE-SECRET-KEY-1' "$d/identity-other.txt")")
  # The rarest slot (29 February 03:00 UTC) and the smallest catch-up (1m): no scheduled run, and no
  # catch-up of a missed one at the start, during a spec. The runs are the spec's own.
  s3_flags=(--backup-s3-endpoint "$E2E_FAKE_S3" --backup-s3-allow-http --backup-s3-path-style --backup-s3-bucket "$E2E_S3_BUCKET"
    --backup-s3-credentials-dir "$d/creds" --backup-recipients "$pub" --backup-schedule "0 3 29 2 *" --backup-catchup 1m)
}

# The scripted Mattermost-compatible API v4 server (fake-mm.mjs) on a free port. Sets E2E_FAKE_MM,
# E2E_MM_WS, E2E_MM_TOKEN and E2E_MM_CHANNEL_ID; puts the bot token on the leak list so the server
# log must never contain it.
start_fake_mm() {
  rm -f "$work/fakemm.port"
  E2E_MM_TOKEN="e2e-mm-tok-$(pw)"
  E2E_MM_CHANNEL_ID="chan000000000000000alerts0"
  export E2E_MM_TOKEN E2E_MM_CHANNEL_ID
  LEAKS+=("$E2E_MM_TOKEN")
  FAKE_MM_PORT=0 FAKE_MM_PORT_FILE="$work/fakemm.port" FAKE_MM_TOKEN="$E2E_MM_TOKEN" FAKE_MM_CHANNEL_ID="$E2E_MM_CHANNEL_ID" \
    node "$here/fake-mm.mjs" >"$work/fakemm.log" 2>&1 &
  fakemm=$!
  for _ in $(seq 100); do
    [ -s "$work/fakemm.port" ] && break
    kill -0 "$fakemm" 2>/dev/null || { echo "error: fake Mattermost-compatible server did not start:" >&2; cat "$work/fakemm.log" >&2; return 1; }
    sleep 0.1
  done
  local mp
  mp="$(cat "$work/fakemm.port")"
  export E2E_FAKE_MM="http://127.0.0.1:$mp"
  export E2E_MM_WS="ws://127.0.0.1:$mp/api/v4/websocket"
}

rss() { awk '/VmRSS/ {print $2 " kB"}' "/proc/$(cat "$E2E_SERVER_PIDFILE" 2>/dev/null)/status" 2>/dev/null || echo "n/a"; }

# Values the specs put in Secrets and YAML. The server output (logs and audit
# lines) must never contain them.
LEAKS=(e2e-fake-pw-7Qx9Zr e2e-nav-secret-Tq8Wm ZTJlLWZha2UtcHct e2e-reveal- ZTJlLXJldmVhbC e2e-yaml-marker e2e-helm-pw- ZTJlLWhlbG0tcHct)
scan_log() { # file
  local hit=0
  for v in "${LEAKS[@]}"; do
    if grep -qF -- "$v" "$1"; then
      echo "   LEAK: server output contains '$v'" >&2
      hit=1
    fi
  done
  # The kubelet token must not reach the log either.
  if [ -n "${volstats_token:-}" ] && [ -s "$volstats_token" ] && grep -qF -- "$(cat "$volstats_token")" "$1"; then
    echo "   LEAK: server output contains the volume statistics token" >&2
    hit=1
  fi
  return "$hit"
}

declare -A result
pw() { head -c 18 /dev/urandom | base64 | tr -d '/+=' ; }

add_users() { # users file
  # One directory per mode: the clusters store (with the sealed access table of the primary cluster) and the
  # keys sit next to the users file, so a mode must not see another mode's.
  mkdir -p "$(dirname "$1")"
  export E2E_USERS_FILE="$1" E2E_BIN="$bin"
  export E2E_VIEWER=e2e-viewer E2E_ADMIN=e2e-admin
  E2E_VIEWER_PW="e2e-$(pw)"
  E2E_ADMIN_PW="e2e-$(pw)"
  # A third account for the access-table spec (local-write): in k9w:viewer like the viewer, until the
  # spec's own table entries say otherwise.
  export E2E_SCOPED=e2e-scoped
  E2E_SCOPED_PW="e2e-$(pw)"
  export E2E_VIEWER_PW E2E_ADMIN_PW E2E_SCOPED_PW
  printf '%s\n' "$E2E_VIEWER_PW" | "$bin" user add "$E2E_VIEWER" --group k9w:viewer --password --users-file "$1" >/dev/null
  printf '%s\n' "$E2E_ADMIN_PW" | "$bin" user add "$E2E_ADMIN" --group k9w:super-admin --password --users-file "$1" >/dev/null
  printf '%s\n' "$E2E_SCOPED_PW" | "$bin" user add "$E2E_SCOPED" --group k9w:viewer --password --users-file "$1" >/dev/null
  # Since assess-1 D3 a new install gives viewers and editors no namespace until an administrator
  # assigns some: give the groups all namespaces of the primary cluster, as the specs expect.
  printf '%s' '[{"subject":"group","name":"k9w:viewer","role":"viewer","namespaces":[]},{"subject":"group","name":"k9w:editor","role":"editor","namespaces":[]}]' |
    "$bin" cluster access default --set - --users-file "$1" >/dev/null 2>&1 || { echo "   cannot set the access table of the primary cluster" >&2; return 1; }
}

run_mode() {
  local mode="$1" rc=0
  echo "== $mode"
  export E2E_SERVER_LOG="$work/$mode.log"
  # Passkeys need a host name: browsers have none for an IP address. localhost is the one
  # that works over plain HTTP; the server still listens on 127.0.0.1 only.
  local host=127.0.0.1
  [ "$mode" != local-passkey ] || host=localhost
  export E2E_ORIGIN="http://$host:$port"
  export E2E_BASE="$E2E_ORIGIN$E2E_PATH"
  helm_fixtures || { result[$mode]=1; return 0; }
  case "$mode" in
    dev-exec)
      export E2E_EXEC_IDLE=15
      start_server "$mode" --dev-kubeconfig="$E2E_KUBECONFIG" --feature-exec --exec-idle-timeout=15s
      ;;
    dev-noexec)
      # Volume statistics with the token of a minimal ServiceAccount (nodes get,list; nodes/stats get)
      # and no certificate check: kind's kubelet certificates are self-signed.
      volstats_token="$work/volstats.token"
      kc -n k9w-e2e-vol create token k9w-e2e-volstats --duration=2h >"$volstats_token"
      export E2E_VOLSTATS=1
      start_server "$mode" --dev-kubeconfig="$E2E_KUBECONFIG" --volume-stats --volume-stats-interval=10s \
        --volume-stats-token-file "$volstats_token" --volume-stats-insecure-skip-tls-verify
      ;;
    dev-write)
      # --rightsizing: it is off by default (dev-rightsizing.spec.mjs).
      start_server "$mode" --dev-kubeconfig="$E2E_KUBECONFIG" --read-only=false --feature-secret-reveal --rightsizing
      ;;
    local)
      add_users "$work/local/users.json"
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE" --feature-exec --cluster-allow-cidrs 127.0.0.0/8
      ;;
    local-webkit)
      # Sign-in in WebKit only: it does not keep the Secure cookie over http, and k9w must say so.
      add_users "$work/local-webkit/users.json"
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE"
      ;;
    local-write)
      add_users "$work/local-write/users.json"
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE" --read-only=false --feature-secret-reveal --cluster-allow-cidrs 127.0.0.0/8
      ;;
    dev-pf)
      # The forwards on their own origin: the same server under another host name.
      pf_fixtures || { result[$mode]=1; return 0; }
      export E2E_PF_ORIGIN="http://localhost:$port"
      start_server "$mode" --dev-kubeconfig="$E2E_KUBECONFIG" --feature-port-forward --port-forward-origin "$E2E_PF_ORIGIN"
      ;;
    local-pf)
      pf_fixtures || { result[$mode]=1; return 0; }
      add_users "$work/local-pf/users.json"
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE" --feature-port-forward --protected-namespaces k9w-e2e-pf-locked
      ;;
    local-traffic)
      # The traffic map from a scripted Prometheus with service graph series. The viewer reads every
      # namespace, the scoped account only k9w-e2e.
      add_users "$work/local-traffic/users.json"
      # The Kubernetes side of the scoped account's row: without it the API server refuses its lists.
      kc -n k9w-e2e create rolebinding k9w-e2e-ns-viewer --clusterrole=view --group=k9w:ns:k9w-e2e:viewer --dry-run=client -o yaml | kc apply -f - >/dev/null
      printf '%s' "[{\"subject\":\"user\",\"name\":\"$E2E_VIEWER\",\"role\":\"viewer\",\"namespaces\":[]},{\"subject\":\"user\",\"name\":\"$E2E_SCOPED\",\"role\":\"viewer\",\"namespaces\":[\"k9w-e2e\"]}]" |
        "$bin" cluster access default --set - --users-file "$E2E_USERS_FILE" >/dev/null 2>&1 || { echo "   cannot set the access table" >&2; result[$mode]=1; return 0; }
      export FAKE_PROM_TRAFFIC=1
      start_fake_prom || { unset FAKE_PROM_TRAFFIC; result[$mode]=1; return 0; }
      unset FAKE_PROM_TRAFFIC
      printf 'clusters:\n  default:\n    kind: prometheus\n    url: %s\n' "$E2E_FAKE_PROM" >"$work/local-traffic/metrics.yaml"
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE" --read-only=false --metrics-config "$work/local-traffic/metrics.yaml"
      ;;
    local-security)
      # The security check on a service with an open actuator behind a gateway. The namespace is made
      # anew: the spec closes the endpoint in the running pod.
      kc delete namespace k9w-e2e-sec --ignore-not-found --timeout=90s >/dev/null
      kc apply -f "$here/fixtures-security.yaml" >/dev/null
      { kc -n k9w-e2e-sec rollout status deploy/auth --timeout=120s && kc -n k9w-e2e-sec rollout status deploy/gateway --timeout=60s; } >/dev/null || { echo "   the security fixtures are not ready" >&2; result[$mode]=1; return 0; }
      add_users "$work/local-security/users.json"
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE" --security-schedule=off
      ;;
    local-debug)
      debug_fixtures || { result[$mode]=1; return 0; }
      add_users "$work/local-debug/users.json"
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE" --feature-exec --cluster-allow-cidrs 127.0.0.0/8
      ;;
    local-passkey)
      add_users "$work/local-passkey/users.json"
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE" --feature-exec --cluster-allow-cidrs 127.0.0.0/8 --trusted-proxies 127.0.0.1
      ;;
    local-backup)
      # A restore replaces the whole state: its own server and data directory. The scheduled backups go
      # to a scripted S3 (fake-s3.mjs), encrypted to a new age key; the spec holds the identity.
      # The scripted model provider makes stored AI conversations, left out of a backup or kept.
      start_fake_s3 || { result[$mode]=1; return 0; }
      start_fake || { result[$mode]=1; return 0; }
      add_users "$work/local-backup/users.json"
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE" --cluster-allow-cidrs 127.0.0.0/8 --feature-ai --ai-config "$ai_config" "${s3_flags[@]}"
      ;;
    dev-ai)
      start_fake || { result[$mode]=1; return 0; }
      start_server "$mode" --dev-kubeconfig="$E2E_KUBECONFIG" --read-only=false --feature-ai --ai-config "$ai_config"
      ;;
    dev-ai-readonly)
      start_fake || { result[$mode]=1; return 0; }
      start_server "$mode" --dev-kubeconfig="$E2E_KUBECONFIG" --feature-ai --ai-config "$ai_config"
      ;;
    local-ai)
      start_fake || { result[$mode]=1; return 0; }
      add_users "$work/local-ai/users.json"
      # E2E_SEED_STATS=1: 60 days of made-up usage in stats.json, to look at the Statistics charts.
      [ -z "${E2E_SEED_STATS:-}" ] || node "$here/seed-stats.mjs" "$work/local-ai"
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE" --read-only=false --feature-ai --ai-config "$ai_config" --cluster-allow-cidrs 127.0.0.0/8
      ;;
    local-ai-console)
      # No --ai-config: the console sets the providers, which it may not change when a file does.
      start_fake || { result[$mode]=1; return 0; }
      add_users "$work/local-ai-console/users.json"
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE" --read-only=false --feature-ai --cluster-allow-cidrs 127.0.0.0/8
      ;;
    local-mm)
      start_fake_mm || { result[$mode]=1; return 0; }
      start_fake || { result[$mode]=1; return 0; }
      add_users "$work/local-mm/users.json"
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE" --feature-ai --ai-config "$ai_config" \
        --alerts-mattermost-edit-interval=1s --cluster-allow-cidrs 127.0.0.0/8
      ;;
    alertmanager)
      # k9w as an Alertmanager (local-alertmanager.spec.mjs). The receiver listens on all addresses of the
      # host: the pods reach it at the docker network's gateway. DOCKER_CONFIG without the credential helper
      # (the helper is not on the PATH of a non-interactive shell).
      command -v docker >/dev/null && command -v go >/dev/null || { echo "error: alertmanager needs docker and go" >&2; result[$mode]=1; return 0; }
      local -x DOCKER_CONFIG="$work/docker"
      mkdir -p "$DOCKER_CONFIG"
      echo '{}' >"$DOCKER_CONFIG/config.json"
      [ ! -d "$HOME/.docker/cli-plugins" ] || ln -sfn "$HOME/.docker/cli-plugins" "$DOCKER_CONFIG/cli-plugins"
      am_images || { echo "error: cannot load the images of the alertmanager mode" >&2; result[$mode]=1; return 0; }
      mkdir -p "$work/bin"
      GOBIN="$work/bin" go install github.com/prometheus/alertmanager/cmd/amtool@v0.35.1 || { echo "error: cannot install amtool v0.35.1" >&2; result[$mode]=1; return 0; }
      export E2E_AM_DIR="$work/alertmanager" E2E_AMTOOL="$work/bin/amtool" E2E_AM_PORT="${E2E_AM_PORT:-19094}"
      E2E_AM_HOST_IP="${E2E_AM_HOST_IP:-$(docker network inspect kind -f '{{range .IPAM.Config}}{{.Gateway}} {{end}}' | tr ' ' '\n' | grep -E '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$' | head -1)}"
      export E2E_AM_HOST_IP
      [ -n "$E2E_AM_HOST_IP" ] || { echo "error: no gateway address of the docker network kind" >&2; result[$mode]=1; return 0; }
      # An existing namespace might belong to another run. Only clean up
      # fixtures this process created.
      kc create ns k9w-e2e-am >/dev/null || { result[$mode]=1; return 0; }
      export E2E_AM_GRAFANA="k9w-e2e-grafana-${work##*/}" E2E_AM_KARMA="k9w-e2e-karma-${work##*/}"
      current=alertmanager
      start_fake_hook || { result[$mode]=1; return 0; }
      add_users "$work/alertmanager/users.json"
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE" --cluster-allow-cidrs 127.0.0.0/8 --alerts-listen "0.0.0.0:$E2E_AM_PORT"
      ;;
    local-authz)
      # Several clusters, kubeconfigs and users (local-authz.spec.mjs): the second cluster comes in four
      # times through ServiceAccounts the spec makes (impersonation, view only, per namespace, revoked).
      if [ -z "${E2E_SECOND_KUBECONFIG:-}" ]; then
        echo "error: local-authz needs E2E_SECOND_KUBECONFIG (a second kind cluster)" >&2
        result[$mode]=1
        return 0
      fi
      start_fake || { result[$mode]=1; return 0; }
      export E2E_USERS_FILE="$work/local-authz/users.json" E2E_BIN="$bin" E2E_INSTALL_NAME=e2e-authz E2E_AUTHZ_PROTECTED=authz-locked
      mkdir -p "$work/local-authz"
      # The spec makes its own accounts; this one only makes the users file exist.
      printf '%s\n' "e2e-$(pw)" | "$bin" user add e2e-authz-boot --group k9w:super-admin --password --users-file "$E2E_USERS_FILE" >/dev/null
      start_server "$mode" --kubeconfig="$E2E_KUBECONFIG" --users-file "$E2E_USERS_FILE" --read-only=false --feature-exec --feature-port-forward \
        --feature-ai --ai-config "$ai_config" --cluster-allow-cidrs 127.0.0.0/8 --protected-namespaces "$E2E_AUTHZ_PROTECTED" --install-name "$E2E_INSTALL_NAME"
      ;;
    *)
      echo "unknown mode $mode" >&2
      return 2
      ;;
  esac
  [ "$mode" = alertmanager ] || echo "   idle RSS: $(rss)"
  # Failure screenshots and traces land in hack/e2e/test-results (git-ignored).
  # E2E_RESULTS (default test-results) lets two runs of one mode go side by side.
  res="$results/$mode"
  rm -rf "$res"
  local -a args=()
  [ -z "${E2E_GREP:-}" ] || args+=(--grep "$E2E_GREP")
  (cd "$here" && E2E_OUT="$res" node node_modules/@playwright/test/cli.js test --project "$mode" "${args[@]}") || rc=$?
  [ "$mode" = alertmanager ] || echo "   RSS after the run: $(rss)"
  scan_log "$work/$mode.log" || rc=1
  if [ "$rc" -ne 0 ]; then
    echo "-- server log ($mode), last 40 lines:"
    tail -40 "$work/$mode.log"
    keep_logs "$mode"
  fi
  stop_server
  stop_fake
  stop_alertmanager
  result[$mode]=$rc
  return 0
}

cd "$here"
[ -d node_modules/@playwright/test ] || npm ci --no-audit --no-fund
for m in "${modes[@]}"; do run_mode "$m"; done

failed=0
echo "== summary"
for m in "${modes[@]}"; do
  if [ "${result[$m]}" -eq 0 ]; then echo "   $m: passed"; else echo "   $m: FAILED"; failed=1; fi
done
exit "$failed"
