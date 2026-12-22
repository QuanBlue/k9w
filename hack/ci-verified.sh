#!/usr/bin/env bash
# Prints "true" when a commit has passed the image workflow (ci and e2e included) on its push to
# the default branch, else "false": hack/ci-verified.sh <owner/repo> <sha> <default branch>
# image.yml asks before it repeats those checks for a version tag. A run still going is waited
# for (VERIFY_WAIT, 60 minutes): usually the tag follows the push by a few minutes. Any doubt,
# an API error included, is "false", which means the checks run again. Needs gh with GH_TOKEN.
set -uo pipefail

[[ $# -eq 3 ]] || { echo "usage: $0 <owner/repo> <sha> <branch>" >&2; exit 2; }
repo="$1" sha="$2" branch="$3"
deadline=$((SECONDS + ${VERIFY_WAIT:-3600}))
errors=0
while :; do
  # Status and conclusion are the ones of the latest attempt of the run.
  if state="$(gh api "repos/$repo/actions/workflows/image.yml/runs?head_sha=$sha&event=push&branch=$branch&per_page=1" \
    --jq '.workflow_runs[0] | if . == null then "none" elif .head_sha != "'"$sha"'" or .head_branch != "'"$branch"'" then "none" elif .status == "completed" then .conclusion else "running" end')"; then
    errors=0
  else
    errors=$((errors + 1))
    state=error
  fi
  echo "image run of $sha on $branch: $state" >&2
  case "$state" in
    success) echo true; exit 0 ;;
    running) ;;
    error) ((errors < 5)) || { echo false; exit 0; } ;;
    *) echo false; exit 0 ;;
  esac
  ((SECONDS < deadline)) || { echo "gave up waiting" >&2; echo false; exit 0; }
  sleep "${VERIFY_POLL:-30}"
done
