#!/usr/bin/env bash
# 紅線：單一純 Go 執行檔，不得依賴 cgo。三個桌面平台都要能在本機交叉編譯。
set -eu
cd "$(dirname "$0")/.."
for target in darwin/arm64 windows/amd64 linux/amd64; do
  CGO_ENABLED=0 GOOS="${target%/*}" GOARCH="${target#*/}" go build -o /dev/null ./...
  echo "cross-build: $target ok"
done
