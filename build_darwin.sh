#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"

ARCH="${1:-$(uname -m)}"
case "$ARCH" in
  arm64|aarch64) GOARCH="arm64" ;;
  x86_64|amd64)  GOARCH="amd64" ;;
  *)
    echo "Unsupported architecture: $ARCH" >&2
    exit 1
    ;;
esac

OUT="wx_channel_darwin_${GOARCH}"
echo "Building ${OUT} (CGO_ENABLED=1 GOOS=darwin GOARCH=${GOARCH})..."
CGO_ENABLED=1 GOOS=darwin GOARCH="${GOARCH}" go build -trimpath -o "${OUT}" .
echo "Done: ${OUT}"
