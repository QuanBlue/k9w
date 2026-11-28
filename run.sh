#!/usr/bin/env bash
# Build w9s and (re)start it in the background for a local review.
#
#   ./run.sh                 dev mode (no login), shell on, read-only      -> http://127.0.0.1:8080
#   ./run.sh --dev --rw      dev mode with edit/delete/scale/restart and Secret reveal
#   ./run.sh --local         local mode: login + TOTP, users in .run/users.json
#   ./run.sh --path /a/w9s   serve under a sub path (http://127.0.0.1:8080/a/w9s/)
#   ./run.sh --stop | --status | --logs
#
# Options:
#   --dev | --local        mode (default --dev)
#   --rw                   allow writes and Secret reveal (--read-only=false --feature-secret-reveal)
#   --no-shell             do not enable the shell (--feature-exec is on by default here)
#   --port N               port on 127.0.0.1 (default 8080, env W9S_PORT)
#   --path /p              base path, e.g. /a/w9s
#   --kubeconfig FILE      kubeconfig; remembered for later runs (first default: $KUBECONFIG, else ~/.kube/config)
#   --context NAME         kubeconfig context (default: current)
#   --no-build             restart the last build without rebuilding
#   --fg                   run in the foreground (Ctrl-C stops it)
#   -h | --help
#
# Logs go to .run/w9s-PORT.log. The running binary is a copy in .run/, so a rebuild
# does not touch the server until the next restart.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
state="$root/.run"
mode=dev rw=0 shell=1 build=1 fg=0 action=start
port="${W9S_PORT:-8080}" base="" ctx="" kubeconfig=""

die() { echo "run.sh: $*" >&2; exit 1; }
usage() { awk 'NR > 1 && /^#/ { sub(/^# ?/, ""); print; next } NR > 1 { exit }' "${BASH_SOURCE[0]}"; }

while [ $# -gt 0 ]; do
  case "$1" in
    --dev) mode=dev ;;
    --local) mode=local ;;
    --rw) rw=1 ;;
    --no-shell) shell=0 ;;
    --port) port="${2:?--port needs a value}"; shift ;;
    --path) base="${2:?--path needs a value}"; shift ;;
    --kubeconfig) kubeconfig="${2:?--kubeconfig needs a file}"; shift ;;
    --context) ctx="${2:?--context needs a name}"; shift ;;
    --no-build) build=0 ;;
    --fg) fg=1 ;;
    --stop) action=stop ;;
    --status) action=status ;;
    --logs) action=logs ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option $1 (see --help)" ;;
  esac
  shift
done

[[ "$port" =~ ^[0-9]+$ ]] || die "--port must be a number"
if [ -n "$base" ]; then
  base="/${base#/}"; base="${base%/}"
fi
url="http://127.0.0.1:$port$base/"
mkdir -p "$state"

# Kubeconfig: --kubeconfig, else the one the last run used, else $KUBECONFIG,
# else ~/.kube/config. A given one is remembered for the next run.
if [ -n "$kubeconfig" ]; then
  kubeconfig="$(cd "$(dirname "$kubeconfig")" && pwd)/$(basename "$kubeconfig")"
  echo "$kubeconfig" >"$state/kubeconfig"
elif [ -s "$state/kubeconfig" ]; then
  kubeconfig="$(cat "$state/kubeconfig")"
else
  kubeconfig="${KUBECONFIG:-$HOME/.kube/config}"
  kubeconfig="${kubeconfig%%:*}" # first file of a KUBECONFIG list
fi

# PID of the process listening on the port, if any.
listener() { ss -ltnpH "sport = :$port" 2>/dev/null | grep -o 'pid=[0-9]*' | head -1 | cut -d= -f2; }

stop() {
  local pid
  pid="$(listener || true)"
  [ -n "$pid" ] || { [ -f "$state/w9s-$port.pid" ] && pid="$(cat "$state/w9s-$port.pid")"; }
  if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
    # Only ever stop a w9s process: never whatever else may hold the port.
    local cmd; cmd="$(ps -o args= -p "$pid" || true)"
    [[ "$cmd" == *w9s* ]] || die "port $port is used by another program (pid $pid: $cmd); pick --port"
    kill "$pid"
    for _ in $(seq 50); do kill -0 "$pid" 2>/dev/null || break; sleep 0.1; done
    kill -0 "$pid" 2>/dev/null && kill -9 "$pid"
    echo "stopped w9s (pid $pid) on port $port"
  fi
  rm -f "$state/w9s-$port.pid"
}

case "$action" in
  stop) stop; exit 0 ;;
  logs) exec tail -n 100 -f "$state/w9s-$port.log" ;;
  status)
    pid="$(listener || true)"
    if [ -n "$pid" ]; then
      echo "w9s running on port $port (pid $pid): $(ps -o args= -p "$pid")"
      curl -fsS -o /dev/null "http://127.0.0.1:$port/healthz" && echo "healthz: ok" || echo "healthz: not answering"
    else
      echo "nothing listening on port $port"
    fi
    exit 0 ;;
esac

# Tools: Go and node may only be on PATH in an interactive shell.
for d in /usr/local/go/bin "$HOME/go/bin" "$HOME/.local/bin"; do [ -d "$d" ] && PATH="$PATH:$d"; done
if ! command -v npm >/dev/null && [ -d "$HOME/.nvm/versions/node" ]; then
  PATH="$(ls -d "$HOME"/.nvm/versions/node/*/bin | sort -V | tail -1):$PATH"
fi
export PATH

[ -f "$kubeconfig" ] || die "kubeconfig $kubeconfig not found; pass --kubeconfig FILE"

if [ "$build" = 1 ]; then
  echo "building (make build)..."
  (cd "$root" && make build >"$state/build.log" 2>&1) || { tail -30 "$state/build.log"; die "build failed (full log: .run/build.log)"; }
fi
[ -x "$root/bin/w9s" ] || die "bin/w9s not found; run without --no-build"

args=(serve --listen "127.0.0.1:$port" --external-url "http://127.0.0.1:$port$base")
[ -n "$ctx" ] && args+=(--context "$ctx")
[ "$shell" = 1 ] && args+=(--feature-exec)
[ "$rw" = 1 ] && args+=(--read-only=false --feature-secret-reveal)
if [ "$mode" = dev ]; then
  args+=(--dev-kubeconfig="$kubeconfig")
else
  users="$state/users.json"
  args+=(--kubeconfig "$kubeconfig" --users-file "$users")
fi

stop
# A new file renamed over the old one: never write into a binary that may still run.
cp "$root/bin/w9s" "$state/w9s.new" && mv -f "$state/w9s.new" "$state/w9s"

if [ "$mode" = local ] && ! "$state/w9s" user list --users-file "$state/users.json" 2>/dev/null | tail -n +2 | grep -q .; then
  echo "local mode has no users yet. Create one (it asks for the password), then rerun ./run.sh --local:"
  echo "  .run/w9s user add <name> --group w9s:admin --users-file .run/users.json"
fi

echo "starting: w9s ${args[*]}"
if [ "$fg" = 1 ]; then
  exec "$state/w9s" "${args[@]}"
fi
setsid -f nohup "$state/w9s" "${args[@]}" >"$state/w9s-$port.log" 2>&1 </dev/null
for _ in $(seq 100); do
  pid="$(listener || true)"
  if [ -n "$pid" ] && curl -fsS -o /dev/null "http://127.0.0.1:$port/healthz" 2>/dev/null; then
    echo "$pid" >"$state/w9s-$port.pid"
    echo "w9s is up: $url  (pid $pid, logs: ./run.sh --port $port --logs)"
    exit 0
  fi
  sleep 0.1
done
tail -20 "$state/w9s-$port.log"
die "w9s did not start (full log: .run/w9s-$port.log)"
