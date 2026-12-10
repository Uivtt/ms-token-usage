#!/bin/sh
# 用法: ./build.sh [目标GOARCH，默认本机]
set -e
ARCH="${1:-$(go env GOARCH)}"
OS="$(go env GOOS)"
[ "$OS" = "darwin" ] && EXT="dylib" || EXT="so"
[ "$OS" = "windows" ] && EXT="dll"
OUT="dist/${OS}-${ARCH}/ms-token-usage.${EXT}"
mkdir -p "dist/${OS}-${ARCH}"
echo "building ${OS}/${ARCH} -> ${OUT}"
CGO_ENABLED=1 GOOS="${OS}" GOARCH="${ARCH}" \
  go build -buildmode=c-shared -ldflags "-s -w" -o "${OUT}" .
ls -lh "${OUT}"
