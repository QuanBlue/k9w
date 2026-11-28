#!/usr/bin/env bash
# Regenerates the favicon set from the brand mark (assets/logo.svg).
# Writes to assets/ (used by the landing page) and web/public/ (served by the app).
# Needs ImageMagick (`convert`). Usage: ./hack/gen-icons.sh
set -euo pipefail

cd "$(dirname "$0")/.."
src=assets/logo.svg
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

render() { convert -background none -density 384 "$src" -resize "$1x$1" "$2"; }

for s in 16 32 48 192 512; do render "$s" "$tmp/icon-$s.png"; done
convert "$tmp/icon-16.png" "$tmp/icon-32.png" "$tmp/icon-48.png" "$tmp/favicon.ico"

# Full-bleed variants on the brand orange: maskable (glyph inside the 80% safe zone)
# and Apple touch icon (iOS rounds the corners itself, no transparency).
convert -size 512x512 xc:'#ffa500' \( -background none -density 384 "$src" -resize 400x400 \) \
  -gravity center -composite "$tmp/icon-maskable-512.png"
convert "$tmp/icon-maskable-512.png" -resize 180x180 "$tmp/apple-touch-icon.png"

for dir in assets web/public; do
  cp "$src" "$dir/favicon.svg"
  cp "$tmp/favicon.ico" "$tmp/apple-touch-icon.png" \
     "$tmp/icon-192.png" "$tmp/icon-512.png" "$tmp/icon-maskable-512.png" "$dir/"
done
echo "icons written to assets/ and web/public/"
