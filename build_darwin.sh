#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"

ARCH="${1:-$(uname -m)}"
case "$ARCH" in
  arm64|aarch64) GOARCH="arm64"; RELEASE_ARCH="arm64" ;;
  x64|x86_64|amd64) GOARCH="amd64"; RELEASE_ARCH="x64" ;;
  *)
    echo "Unsupported architecture: $ARCH" >&2
    exit 1
    ;;
esac

OUT="wx_channel_darwin_${RELEASE_ARCH}"
BUILD_DIR="$(mktemp -d "./${OUT}.XXXXXX")"
trap 'rm -rf "$BUILD_DIR"' EXIT
BINARY="$BUILD_DIR/video_channel"
echo "Building ${OUT} (CGO_ENABLED=1 GOOS=darwin GOARCH=${GOARCH})..."
# 让 Go 和 cgo 使用同一最低系统版本，避免 C 对象继承构建机的新 SDK 默认目标。
DEPLOYMENT_TARGET="${MACOSX_DEPLOYMENT_TARGET:-13.0}"
MIN_OS_FLAG="-mmacosx-version-min=$DEPLOYMENT_TARGET"
MACOSX_DEPLOYMENT_TARGET="$DEPLOYMENT_TARGET" \
  CGO_CFLAGS="${CGO_CFLAGS:--O2 -g} $MIN_OS_FLAG" \
  CGO_LDFLAGS="${CGO_LDFLAGS:--O2 -g} $MIN_OS_FLAG" \
  CGO_ENABLED=1 GOOS=darwin GOARCH="$GOARCH" go build -trimpath -o "$BINARY" .
bash scripts/sign-video-channel-darwin.sh "$BINARY"
mv -f "$BINARY" "$OUT"
echo "Done: ${OUT}"
