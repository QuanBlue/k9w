#!/usr/bin/env bash
# go test for CI: hack/go-test-retry.sh <go test args and packages...>
# When tests fail, the packages that failed run once more, so that one flaky test does not stop a
# release. The first failure stays visible as a warning: fix it. A data race, a build error or a
# failure that names no package is never tried again.
set -uo pipefail

[[ $# -gt 0 ]] || { echo "usage: $0 <go test args...>" >&2; exit 2; }
log="$(mktemp)"
trap 'rm -f "$log"' EXIT
go test "$@" 2>&1 | tee "$log"
code=${PIPESTATUS[0]}
((code != 0)) || exit 0
if grep -qE 'WARNING: DATA RACE|\[(build|setup) failed\]' "$log"; then
  exit "$code"
fi
mapfile -t failed < <(awk -F'\t' '$1 == "FAIL" && $2 != "" { print $2 }' "$log" | sort -u)
((${#failed[@]} > 0)) || exit "$code"
flags=()
for a in "$@"; do [[ "$a" != -* ]] || flags+=("$a"); done
echo "::warning title=Flaky or broken Go tests::$(grep -oE '^ *--- FAIL: [^ ]+' "$log" | awk '{print $3}' | sort -u | head -20 | paste -sd' ') failed in ${failed[*]}; running those packages once more"
go test -count=1 "${flags[@]}" "${failed[@]}"
