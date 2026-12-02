#!/bin/bash
# Restarts the server of the running mode, as a rollout does: SIGTERM (a graceful shutdown),
# then the same command line with the same data directory. A spec runs it (lib.mjs
# restartServer) to check what survives a restart. run.sh sets the variables.
set -euo pipefail
: "${E2E_SERVER_CMD:?run hack/e2e/run.sh}" "${E2E_SERVER_PIDFILE:?}" "${E2E_SERVER_LOG:?}" "${E2E_BASE:?}"

pid=$(cat "$E2E_SERVER_PIDFILE")
# The first server is a child of run.sh, which waits for Playwright meanwhile: once it exits it
# is a zombie until run.sh reaps it, so look at its state instead of kill -0. Read the state once:
# run.sh can reap it between two reads, and a stat that is gone (no state) means it has stopped.
alive() {
  local s
  s=$(awk '{print $3}' "/proc/$1/stat" 2>/dev/null) || return 1
  [ -n "$s" ] && [ "$s" != Z ] && [ "$s" != X ]
}
t0=$(date +%s%N)
kill "$pid" 2>/dev/null || true
# The server bounds its shutdown at 25 s (10 s drain, 15 s close; cmd/k9w closeTimeout), under
# the chart's terminationGracePeriodSeconds of 45 s; it normally takes well under a second.
gone=0
for _ in $(seq 800); do
  if ! alive "$pid"; then
    gone=1
    break
  fi
  sleep 0.05
done
if [ "$gone" = 0 ]; then
  echo "restart.sh: server $pid did not stop in 40 s; its goroutines are in the server log" >&2
  # SIGQUIT makes the Go runtime write every goroutine's stack to the log, and exit.
  echo "--- restart.sh: server did not stop in 40 s; goroutine dump follows ---" >>"$E2E_SERVER_LOG"
  kill -QUIT "$pid" 2>/dev/null || true
  sleep 2
  exit 1
fi
stopped="server stopped in $((($(date +%s%N) - t0) / 1000000)) ms"
echo "--- restart.sh: $stopped ---" >>"$E2E_SERVER_LOG"
# The server log goes with a passing run; E2E_RESTART_LOG, if set, keeps the times.
[ -z "${E2E_RESTART_LOG:-}" ] || echo "$stopped" >>"$E2E_RESTART_LOG"
echo "--- restart.sh: server restarted ---" >>"$E2E_SERVER_LOG"
setsid bash -c "exec $(cat "$E2E_SERVER_CMD")" </dev/null >>"$E2E_SERVER_LOG" 2>&1 &
echo $! >"$E2E_SERVER_PIDFILE"
for _ in $(seq 150); do
  curl -sf -o /dev/null "$E2E_BASE/healthz" && exit 0
  sleep 0.1
done
echo "restart.sh: the server did not start again:" >&2
tail -20 "$E2E_SERVER_LOG" >&2
exit 1
