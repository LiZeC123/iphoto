#!/usr/bin/env bash
# 构建并归档三平台发布包：iphoto、imeta、itkit 与随包文档。
# 用法： make release VERSION=1.2.3
#   或： bash scripts/package-release.sh 1.2.3
# 不生成压缩包、直接输出各平台目录：
#   make release-unpacked
#   或： bash scripts/package-release.sh 1.2.3 --unpacked
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
# shellcheck source=scripts/env.sh
source scripts/env.sh

VERSION="${1:-${VERSION:-dev}}"
MODE="${2:-archive}"
if [[ "$MODE" != "archive" && "$MODE" != "--unpacked" ]]; then
  echo "未知输出模式: $MODE（只支持 --unpacked）" >&2
  exit 2
fi
if [[ -z "$VERSION" ]]; then
  VERSION=dev
fi

DIST="$ROOT/dist"
STAGE="$DIST/.stage"
if [[ "$MODE" == "--unpacked" ]]; then
  STAGE="$DIST"
fi
DOCS=(README.md LICENSE THIRD-PARTY-NOTICES.md logo.png)

for file in "${DOCS[@]}"; do
  if [[ ! -f "$file" ]]; then
    echo "缺少随包文件: $file" >&2
    exit 1
  fi
done
for tool in tar zip; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "缺少打包工具: $tool" >&2
    exit 1
  fi
done

# dist 是生成目录：清掉旧版本，避免旧的裸二进制混进 Release 资产。
rm -rf "$DIST"
mkdir -p "$STAGE"
if [[ "$MODE" == "archive" ]]; then
  trap 'rm -rf "$STAGE"' EXIT
fi

build_target() {
  local goos=$1
  local goarch=$2
  local label=$3
  local ext=""
  local app_ldflags="-s -w -X main.version=${VERSION}"
  local out="$STAGE/$label"

  if [[ "$goos" == "windows" ]]; then
    ext=".exe"
    app_ldflags+=" -H=windowsgui"
  fi

  echo "==> 构建 ${label}（${goos}/${goarch}，版本 ${VERSION}）"
  mkdir -p "$out"

  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "$app_ldflags" -o "$out/iphoto$ext" ./cmd/app
  # CLI 保持控制台程序（不能加 windowsgui），否则 Windows 用户看不到输出。
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -o "$out/imeta$ext" ./cmd/imeta
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -o "$out/itkit$ext" ./cmd/itkit

  cp "${DOCS[@]}" "$out/"
  chmod 0755 "$out/iphoto$ext" "$out/imeta$ext" "$out/itkit$ext"
  chmod 0644 "$out/README.md" "$out/LICENSE" "$out/THIRD-PARTY-NOTICES.md" "$out/logo.png"

  # 固定随包文件的时间，避免每次构建只因文档拷贝时间不同而产生噪声。
  for file in "$out"/*; do
    touch -t 200001010000 "$file"
  done
  touch -t 200001010000 "$out"
}

package_tar() {
  local label=$1
  TZ=UTC tar -C "$STAGE" -czf "$DIST/$label.tar.gz" "$label"
}

package_zip() {
  local label=$1
  (cd "$STAGE" && TZ=UTC zip -q -r -9 "$DIST/$label.zip" "$label")
}

build_target darwin arm64 iphoto-darwin-arm64
build_target linux amd64 iphoto-linux-amd64
build_target windows amd64 iphoto-windows-amd64

if [[ "$MODE" == "--unpacked" ]]; then
  printf '\n各平台可执行文件已生成到 %s（未打包压缩）：\n' "$DIST"
  for label in iphoto-darwin-arm64 iphoto-linux-amd64 iphoto-windows-amd64; do
    printf '  %s/\n' "$DIST/$label"
  done
else
  package_tar iphoto-darwin-arm64
  package_tar iphoto-linux-amd64
  package_zip iphoto-windows-amd64
  printf '\n发布包已生成到 %s：\n' "$DIST"
  ls -lh "$DIST"/*.tar.gz "$DIST"/*.zip
fi
