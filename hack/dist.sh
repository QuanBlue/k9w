#!/usr/bin/env bash
# The k9w program for users: cross-compiled, one archive per platform, and SHA256SUMS.
# `make dist` builds the web UI first and calls this; release.yml does the same on a version tag.
#
#   VERSION=v1.2.3 LDFLAGS="..." EPOCH=<unix time> hack/dist.sh        # writes dist/
#   hack/dist.sh --check                                               # compile only
#
# With SYFT set to a syft program, each archive also gets an SPDX SBOM of its binary,
# listed in SHA256SUMS like the archives.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

platforms=(linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64)
export CGO_ENABLED=0

if [ "${1:-}" = --check ]; then
  for p in "${platforms[@]}"; do
    echo "check $p"
    GOOS="${p%/*}" GOARCH="${p#*/}" go build -o /dev/null ./cmd/k9w
  done
  exit 0
fi

version="${VERSION:?set VERSION (use make dist)}"
ldflags="${LDFLAGS:?set LDFLAGS (use make dist)}"
epoch="${EPOCH:-0}"
if ((epoch < 315532800)); then epoch=315532800; fi # zip cannot hold a date before 1980
command -v zip >/dev/null || { echo "error: zip not found (needed for the Windows archives)" >&2; exit 1; }

out="$root/dist"
mkdir -p "$out"
rm -f "$out"/k9w_* "$out"/SHA256SUMS*
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT

for p in "${platforms[@]}"; do
  os="${p%/*}" arch="${p#*/}"
  # The file name has no "v", like the chart's.
  name="k9w_${version#v}_${os}_${arch}"
  bin=k9w
  if [ "$os" = windows ]; then bin=k9w.exe; fi
  dir="$stage/$name"
  mkdir -p "$dir"
  echo "build $name"
  GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "$ldflags" -o "$dir/$bin" ./cmd/k9w
  if [ -n "${SYFT:-}" ]; then
    "$SYFT" scan "file:$dir/$bin" --source-name k9w --source-version "$version" -q -o "spdx-json=$out/$name.spdx.json"
  fi
  cp LICENSE README.md "$dir/"
  chmod 0755 "$dir/$bin"
  chmod 0644 "$dir/LICENSE" "$dir/README.md"
  # Same input, same archive: fixed order, owner and times.
  files=(LICENSE README.md "$bin")
  TZ=UTC touch -d "@$epoch" "${files[@]/#/$dir/}"
  if [ "$os" = windows ]; then
    (cd "$dir" && TZ=UTC zip -q -X "$out/$name.zip" "${files[@]}")
  else
    tar -C "$dir" --owner=0 --group=0 --numeric-owner --mtime="@$epoch" -cf - "${files[@]}" | gzip -n -9 >"$out/$name.tar.gz"
  fi
done

(cd "$out" && sha256sum k9w_* >SHA256SUMS)
ls -l "$out"
