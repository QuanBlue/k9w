#!/usr/bin/env bash
# Runs a command until it succeeds: hack/retry.sh <command> [args...]
# For the signing steps of the workflows: the public Sigstore log at times refuses an upload
# with a 5xx and takes the same one a minute later. RETRY_TRIES (10) attempts with waits that
# grow to RETRY_MAX_WAIT (60) seconds; the last failure is the script's exit code.
set -uo pipefail

[[ $# -gt 0 ]] || { echo "usage: $0 <command> [args...]" >&2; exit 2; }
tries="${RETRY_TRIES:-10}"
max_wait="${RETRY_MAX_WAIT:-60}"
wait=10
for ((i = 1; ; i++)); do
  "$@" && exit 0
  code=$?
  if ((i >= tries)); then
    echo "::error::$1 failed $i times, giving up" >&2
    exit "$code"
  fi
  ((wait > max_wait)) && wait=$max_wait
  echo "::warning::$1 failed (try $i of $tries), again in ${wait}s" >&2
  sleep "$wait"
  wait=$((wait * 2))
done
