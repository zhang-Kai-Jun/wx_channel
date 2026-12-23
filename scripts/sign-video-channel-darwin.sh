#!/usr/bin/env bash
set -euo pipefail

BINARY_PATH="${1:?请传入 video_channel 二进制路径}"
SIGNING_IDENTITY="${APPLE_SIGNING_IDENTITY:-}"
# 构建机可以保存本机的证书名称，CI 和单次构建仍可用环境变量覆盖。
if [[ -z "${APPLE_SIGNING_IDENTITY+x}" && -n "${HOME:-}" && -r "$HOME/.wx_channel/signing-identity" ]]; then
  SIGNING_IDENTITY="$(<"$HOME/.wx_channel/signing-identity")"
fi

if [[ -n "$SIGNING_IDENTITY" ]]; then
  /usr/bin/codesign --force --options runtime --timestamp --sign "$SIGNING_IDENTITY" "$BINARY_PATH"
elif /usr/bin/codesign --verify --strict "$BINARY_PATH" 2>/dev/null; then
  # Go 可能已生成临时签名。发布时也保留已经有效的签名和文件哈希。
  echo "已通过签名校验，保留现有签名"
  exit 0
else
  echo "未配置 Developer ID 签名身份，执行 ad-hoc 签名"
  /usr/bin/codesign --force --sign - "$BINARY_PATH"
fi

/usr/bin/codesign --verify --strict "$BINARY_PATH"
