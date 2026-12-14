#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ARCH="${1:-$(uname -m)}"
case "$ARCH" in
  arm64|aarch64) TARGET="arm64-apple-macosx12.0"; OUT_NAME="sph_search_darwin_arm64" ;;
  x86_64|amd64)  TARGET="x86_64-apple-macosx12.0"; OUT_NAME="sph_search_darwin_x64" ;;
  *) echo "Unsupported arch: $ARCH" >&2; exit 1 ;;
esac

OUT_PATH="$SCRIPT_DIR/$OUT_NAME"
echo "Building $OUT_NAME ($TARGET)..."
swiftc -O -target "$TARGET" \
  -framework AppKit \
  -framework ApplicationServices \
  -framework CoreGraphics \
  -framework Foundation \
  "$SCRIPT_DIR/SphSearchMac.swift" \
  -o "$OUT_PATH"

if [[ -n "${APPLE_SIGNING_IDENTITY:-}" ]]; then
  codesign --force --options runtime --timestamp --sign "$APPLE_SIGNING_IDENTITY" "$OUT_PATH"
else
  codesign --force --sign - "$OUT_PATH"
fi
echo "Done: $OUT_PATH"
