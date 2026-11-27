#!/usr/bin/env bash
# Usage: check-image-size.sh <image> [max-bytes]. Fails when the image is larger than max-bytes.
set -euo pipefail

image="${1:?usage: $0 <image> [max-bytes]}"
max="${2:-26214400}"

size="$(docker image inspect --format '{{.Size}}' "$image")"
printf 'image %s: %d bytes (%d.%02d MiB), limit %d bytes\n' "$image" "$size" \
  $((size / 1048576)) $((size % 1048576 * 100 / 1048576)) "$max"
if [ "$size" -gt "$max" ]; then
  echo "error: image exceeds size limit" >&2
  exit 1
fi
