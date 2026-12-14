#!/usr/bin/env bash
set -euo pipefail

# 发布 macOS 版 video_channel 二进制到 TOS，独立使用 latest-darwin-<arch>.json，不影响 Windows 的 latest.json。
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

ARCH="${ARCH:-$(uname -m)}"
case "$ARCH" in
  arm64|aarch64) RELEASE_ARCH="arm64"; MACH_ARCH="arm64" ;;
  x64|x86_64|amd64) RELEASE_ARCH="x64"; MACH_ARCH="x86_64" ;;
  *) echo "Unsupported arch: $ARCH" >&2; exit 1 ;;
esac

PLATFORM="darwin-$RELEASE_ARCH"
BINARY_PATH="${1:-$REPO_ROOT/wx_channel_darwin_$RELEASE_ARCH}"
UPLOADER="${UPLOADER:-tosutil}"
BUCKET="tos://crmspark/plus/video-channel"
PUBLIC_BASE="https://crmspark.tos-cn-shanghai.volces.com/plus/video-channel"

if [[ ! -f "$BINARY_PATH" ]]; then
  echo "Binary not found: $BINARY_PATH" >&2
  exit 1
fi

VERSION="${VERSION:-}"
if [[ -z "$VERSION" ]]; then
  VERSION="$(sed -nE 's/^var Current = "([^"]+)".*/\1/p' "$REPO_ROOT/internal/version/version.go" | head -n 1)"
fi
if [[ -z "$VERSION" ]]; then
  echo "Missing version in internal/version/version.go" >&2
  exit 1
fi
if [[ ! "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+(\.[0-9]+)?$ ]]; then
  echo "Invalid release version: $VERSION" >&2
  exit 1
fi

RELEASE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/video-channel-darwin.XXXXXX")"
trap 'rm -rf "$RELEASE_DIR"' EXIT
RELEASE_BIN="$RELEASE_DIR/video_channel"
MANIFEST_TMP="$RELEASE_DIR/latest-$PLATFORM.json"
cp "$BINARY_PATH" "$RELEASE_BIN"

if ! actual_arch="$(lipo -archs "$RELEASE_BIN")" || [[ "$actual_arch" != "$MACH_ARCH" ]] ||
  ! otool -hv "$RELEASE_BIN" | awk '$5 == "EXECUTE" { found = 1 } END { exit !found }'; then
  echo "Expected a single-architecture macOS $MACH_ARCH executable: $BINARY_PATH" >&2
  exit 1
fi

# 构建阶段已签名。校验并发布同一份副本，保留签名时间戳及已公证的文件哈希。
/usr/bin/codesign --verify --strict "$RELEASE_BIN"

BYTES="$(stat -f%z "$RELEASE_BIN")"
if (( BYTES < 64 || BYTES > 128 * 1024 * 1024 )); then
  echo "Invalid executable size: $BYTES" >&2
  exit 1
fi
SHA256="$(shasum -a 256 "$RELEASE_BIN" | awk '{print $1}')"

cat <<EOF > "$MANIFEST_TMP"
{
  "version": "$VERSION",
  "platform": "$PLATFORM",
  "url": "$PUBLIC_BASE/$SHA256/video_channel",
  "sha256": "$SHA256",
  "bytes": $BYTES
}
EOF

echo "Uploading $RELEASE_BIN -> $BUCKET/$SHA256/video_channel"
if ! "$UPLOADER" cp "$RELEASE_BIN" "$BUCKET/$SHA256/video_channel" -vchecksum; then
  echo "Executable upload failed; latest manifest was not changed" >&2
  exit 1
fi

echo "Uploading manifest -> $BUCKET/latest-$PLATFORM.json"
if ! "$UPLOADER" cp "$MANIFEST_TMP" "$BUCKET/latest-$PLATFORM.json" -vchecksum -contentType=application/json '-cacheControl=no-cache,no-store,must-revalidate'; then
  echo "Latest manifest upload failed" >&2
  exit 1
fi

echo "Published video_channel $VERSION ($PLATFORM, $SHA256)"
