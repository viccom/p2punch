#!/usr/bin/env bash
# 交叉编译 p2punchd：先构建前端（vite embed），再 Go 三架构编译。
# 用法：cd p2punch 根目录；bash docs/build-cli.sh
set -euo pipefail
cd "$(dirname "$0")/.."

echo "==> vite build (embed dist)"
( cd cmd/cli/frontend && npm install --no-audit --no-fund && npm run build )

GO_LDFLAGS="-s -w"
mkdir -p build
for arch in arm64 amd64 arm; do
    echo "==> linux/$arch"
    GOOS=linux GOARCH=$arch go build -ldflags="$GO_LDFLAGS" -trimpath -o "build/p2punchd_linux_$arch" ./cmd/cli
done
file build/p2punchd_*
echo "==> done: build/p2punchd_linux_{arm64,amd64,arm}"