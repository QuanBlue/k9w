#!/bin/bash
# Restarts the server of the running mode, as a rollout does: SIGTERM (a graceful shutdown),
# then the same command line with the same data directory. A spec runs it (lib.mjs
# restartServer) to check what survives a restart. run.sh sets the variables.
set -euo pipefail
: "${E2E_SERVER_CMD:?run hack/e2e/run.sh}" "${E2E_SERVER_PIDFILE:?}" "${E2E_SERVER_LOG:?}" "${E2E_BASE:?}"

pid=$(cat "$E2E_SERVER_PIDFILE")
# The first server is a child of run.sh, which waits for Playwright meanwhile: once it exits it
# is a zombie until run.sh reaps it, so look at its state instead of kill -0.
alive() { [ -r "/proc/$1/stat" ] && [ "$(awk '{print $3}' "/proc/$1/stat" 2>/dev/null)" != Z ]; }
kill "$pid" 2>/dev/null || true
for _ in $(seq 400); do
  alive "$pid" || break
  sleep 0.05
done
if alive "$pid"; then
  echo "restart.sh: server $pid did not stop in 20 s" >&2
  exit 1
fi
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
